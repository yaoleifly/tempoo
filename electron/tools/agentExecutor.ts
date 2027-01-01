import { applySubagentSteers, beginSubagentRun, setSubagentRunMode, touchSubagentActivity } from './subagentControl';
import {
    streamText,
    stepCountIs,
    readUIMessageStream,
    toUIMessageStream,
    wrapLanguageModel,
    type LanguageModel,
    type LanguageModelMiddleware,
    type ModelMessage,
    type StepResult,
    type ToolSet,
    type UIMessage,
} from 'ai';
import { describeEmptySubagentResult, budgetStep } from './emptySubagentResult';
import { hermesToolMiddleware } from '@ai-sdk-tool/parser';
import { splitToolCallMiddleware } from '../hermes-split-tool-calls';
import { withDsmlToolCalls } from '../dsml-tool-calls';

import type { SubagentType, TaskRecord } from './taskManager';
import { coalesceLatest } from './coalesceStream';
import {
    updateTaskResult,
    updateTaskStatus,
    appendTaskMessage,
    updateLastTaskMessage,
    flushLastTaskMessage,
    describeFailure,
    providerErrorWins,
    streamErrorOf,
    noteTaskAgentRunning,
    markTaskRunInBackground,
    getTask,
} from './taskManager';
import { builtInTools } from './builtInTools';
import { getCurrentModelContext, resolveCurrentModel } from './modelRegistry';
import type { SubagentExecutionOptions, SubagentStreamContext } from './subagentStreaming';
import { createSubagentContext, labelSubagentContext } from './subagentStreaming';
import type { MessageDelta, UIPart } from '../streaming-delta-types';
import { toolHooksContext, visitRearviewForTools } from './toolHooks';
import { cleanToolResult } from './toolResultCleaner';
import { bashApprovalGate } from './bash';
import { getBashStreamingInfo } from './bashStreamingContext';
import { rearview } from '../rearview';
import { repairToolCall } from './toolCallRepair';
import { skillsManager } from '../skills/skillsManager';
import { databaseService, type MCPServer, type Provider } from '../database-sqlite';
import { agentTracingService } from '../services/agentTracingService';
import { acpSessionManager, type ACPSessionConfig } from '../acp-session-manager';
import { resolveAcpSpawn } from '../acp-utils';
import { acpAgentKeyEnv, acpAgentModelId, acpAuthMethodFor } from '../acp-launch';
import { codexEphemeral } from '../codex-ephemeral';
import { syncAcpSubagentSession, type AcpLanguageModelLike } from '../acp-session-model';
import { resolveSpawnableCommand } from '../windows-spawn-utils';
import { buildClaudeCodeAgentEnv } from './agentSpawnEnv';
import { getShellInfo, isPwsh } from '../shellDetector';
import { copilotService } from '../copilot-service';
import { spawn } from 'child_process';
import * as path from 'path';
import * as os from 'os';
import * as fs from 'fs';
import { fileURLToPath } from 'url';
import { getWorkspaceRoot, getWorkspaceHostId } from './utils';
import { remoteFolderIsHere, resolveHostIdForPath } from '../remote/remoteHostService';

/**
 * CLI/ACP subagents are LOCAL processes; a remote workspace path does not
 * exist on this machine, so spawning against it fails with a baffling ENOENT.
 * Fail up front with an actionable message instead, unless the SSH host is
 * this very machine and the folder is right here.
 */
async function resolveLocalAgentCwd(workspacePath: string | undefined): Promise<string> {
    const cwd = workspacePath || getWorkspaceRoot();
    const hostId = workspacePath ? resolveHostIdForPath(workspacePath) : getWorkspaceHostId();
    if (hostId !== null && !(await remoteFolderIsHere(hostId, cwd))) {
        throw new Error(
            "This thread's workspace lives on a remote SSH host. CLI subagents (Claude Code / Codex) run locally and are not yet supported on remote workspaces — use the built-in tools (Bash/Read/Edit) instead, which do run on the remote host."
        );
    }
    return cwd;
}
import { getManagedAgentCatalogPrompt, getManagedAgentSystemPrompt, getManagedAgentsSettings, resolveSubagentMaxSteps } from './managedAgents';
import { buildFileSubagentSystemPrompt, findFileSubagent } from './fileSubagents';
import { parseModelString } from '../model-utils';
import { explicitACPModel } from './explicit-acp-model';
import { pluginHooks } from '../plugins/hooks';
import { getAIModelByProviderId, getStatelessResponsesProviderOptions } from '../ai-model';
import { currentLlmSession, subagentSessionId, withSessionHeader } from '../llm-session';
import { acpSpentUsage } from '../acp-usage';
import { recordAuxUsage } from '../usage-tracking';
import { getReasoningProviderOptions, mergeProviderOptions } from '../reasoning-provider-options';
import type { JSONObject } from '@ai-sdk/provider';
import { getStatelessResponseProviderKeys, stripUnpersistedResponseItemIds } from '../stateless-responses';
import { resolveModelCapabilities, resolveModelCapabilitiesFromString } from '../resolve-model-capabilities';
import { contextLimitKey, effectiveContextWindow, parseRejectedTokens, recordRejection } from '../contextLimits';
import { estimateModelMessagesTokens } from '../context-compactor';
import { isTokenLimitError } from '../generation-error';
import { estimateTokensFromText } from '../token-counter';
import { resolveAutoCompactSettings } from '../../shared/lib/autoCompactDefaults';
import { createSubagentCompactionStep } from './subagentCompaction';
import { resolveSubagentVisionInput } from './subagentVision';
import { providerRegistry } from '../plugins/providerRegistry';
import { serviceTierHeader } from '../network-hints';
import { injectPtcExecutor } from './ptcExecutorTool';
import { stripImagesForNonVisionModel } from '../visionImagePolicy';
import { settleUnfinishedToolPart } from '../toolPartSettlement';
import {
    goSubagentError,
    goSubagentFinalResult,
    goSubagentsEnabled,
    resolveGoSubagentProvider,
    goSubagentModelFlags,
    goSubagentPreferredBlocker,
    goSubagentSession,
    runSubagentInGo,
    goSubagentNativeTools,
    type GoSubagentEnd,
} from '../go-subagent-bridge';
import { toolSchemas } from '../go-turn-bridge';
import { pickCoderStrategy } from './coderStrategy';
import { additionalPathsForWorkspacePath } from '../projectFolders';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);

function commandPaths(name: string): string[] {
    const extensions = process.platform === 'win32' ? (process.env.PATHEXT || '.EXE;.CMD;.BAT;.COM').split(';') : [''];
    const matches: string[] = [];
    for (const directory of (process.env.PATH || '').split(path.delimiter).filter(Boolean)) {
        for (const extension of extensions) {
            const candidate = path.join(directory, `${name}${extension}`);
            if (fs.existsSync(candidate)) matches.push(candidate);
        }
    }
    return matches;
}

export { CODER_AGENT_SELECTION_AUTO, CODER_AGENT_SELECTION_BUILTIN, CODER_AGENT_SELECTION_CLAUDE_CODE } from './coderStrategy';

type StoredSettingsShape = {
    chat?: {
        coderAgentProviderId?: string;
    };
};

export type CoderExecutionStrategy =
    | {
          kind: 'builtin';
          displayName: string;
          warning?: string;
      }
    | {
          kind: 'claude-code';
          displayName: string;
          warning?: string;
      }
    | {
          kind: 'acp';
          displayName: string;
          provider: Provider;
          modelId: string;
          warning?: string;
      };

function getStoredSettings(): StoredSettingsShape | null {
    const settingsRow = databaseService.getSettings();
    if (!settingsRow?.settingsData) {
        return null;
    }

    try {
        return JSON.parse(settingsRow.settingsData) as StoredSettingsShape;
    } catch (error) {
        console.warn('[Agent] Failed to parse app settings for coder agent selection:', error);
        return null;
    }
}

function getConfiguredCoderAgentSelection(): string | undefined {
    return getStoredSettings()?.chat?.coderAgentProviderId;
}

function extractPreferredModelId(task: TaskRecord): string | undefined {
    const rawModel = task.model?.trim();
    if (!rawModel) {
        return undefined;
    }

    const parts = rawModel.split(':');
    return parts[parts.length - 1] || rawModel;
}

function getPreferredACPModelId(provider: Provider, task: TaskRecord): string {
    return extractPreferredModelId(task) || provider.models?.[0] || provider.availableModels?.[0]?.id || 'default';
}

/** The task's explicit model when it is on an enabled ACP provider: that agent takes the whole task. */
export function resolveExplicitACPModel(task: Pick<TaskRecord, 'model'>): { provider: Provider; modelId: string } | null {
    return explicitACPModel(task.model, id => databaseService.getProviderByIdFromDatabaseOnly(id));
}

/** `note` takes the task-log lines (go-task-run.ts defers them until the run starts). */
export async function resolvePreferredBuiltinModel(
    task: TaskRecord,
    note: (content: string) => void = content => appendTaskMessage(task.id, 'system', content)
): Promise<LanguageModel | null> {
    const rawModel = task.model?.trim();
    if (!rawModel) {
        return null;
    }

    const parsedModel = parseModelString(rawModel);
    if (!parsedModel) {
        note(`⚠️ Preferred agent model is invalid: ${rawModel}. Falling back to parent conversation model.`);
        return null;
    }

    try {
        // usage:false — the run records one aux row from its totals below (recordSubagentUsage).
        let preferredModel = (await getAIModelByProviderId(parsedModel.providerId, parsedModel.modelId, { usage: false })) as LanguageModel | null;
        if (!preferredModel) {
            note(`⚠️ Preferred agent model is unavailable: ${rawModel}. Falling back to parent conversation model.`);
            return null;
        }

        const preferredCapabilities = await resolveModelCapabilities(parsedModel.providerId, parsedModel.modelId);
        const supportsTools = preferredCapabilities.functionCalling === true;
        if (!supportsTools) {
            preferredModel = wrapLanguageModel({
                model: preferredModel as Parameters<typeof wrapLanguageModel>[0]['model'],
                middleware: [hermesToolMiddleware as LanguageModelMiddleware, splitToolCallMiddleware as LanguageModelMiddleware],
            });
        }
        preferredModel = withDsmlToolCalls(preferredModel, { allowJsonToolCall: supportsTools });

        note(`Using preferred agent model: ${rawModel}`);
        return preferredModel;
    } catch (error) {
        note(
            `⚠️ Failed to initialize preferred agent model ${rawModel}: ${error instanceof Error ? error.message : String(error)}. Falling back to parent conversation model.`
        );
        return null;
    }
}

function getLocalApiServerPort(): number | null {
    const specPath = path.join(os.homedir(), '.config', 'alma', 'api-spec.md');
    if (!fs.existsSync(specPath)) {
        return null;
    }

    try {
        const spec = fs.readFileSync(specPath, 'utf-8');
        const match = spec.match(/http:\/\/localhost:(\d+)/);
        if (!match) {
            return null;
        }

        const port = Number(match[1]);
        return Number.isFinite(port) ? port : null;
    } catch (error) {
        console.warn('[Agent] Failed to read API spec for local server port:', error);
        return null;
    }
}

function requireLocalApiServerPort(providerName: string): number {
    const port = getLocalApiServerPort();
    if (!port) {
        throw new Error(`Local API server port not available for ${providerName}.`);
    }
    return port;
}

async function buildACPConfigForProvider(provider: Provider, modelId: string, requestThreadId?: string, workspacePath?: string): Promise<ACPSessionConfig> {
    if (!provider.acpCommand) {
        throw new Error(`ACP provider "${provider.name}" has no command configured.`);
    }

    const mcpServers = provider.acpMcpServerIds?.length
        ? provider.acpMcpServerIds.map(id => databaseService.getMCPServerById(id)).filter((server): server is MCPServer => server != null)
        : [];

    let apiProviderEnv: ACPSessionConfig['apiProviderEnv'] | undefined;
    let linkedProviderId: string | undefined;
    let targetModelId: string | undefined;

    if (provider.acpApiProviderId) {
        const linkedProvider = databaseService.getProviderByIdFromDatabaseOnly(provider.acpApiProviderId);
        if (!linkedProvider || !linkedProvider.apiKey) {
            throw new Error(`Linked API provider for "${provider.name}" is missing or not authenticated.`);
        }

        if (provider.acpCommand === 'claude-code-acp') {
            let baseURL: string;
            switch (linkedProvider.type) {
                case 'anthropic':
                    baseURL = linkedProvider.baseURL || 'https://api.anthropic.com';
                    break;
                case 'openrouter':
                    baseURL = 'https://openrouter.ai/api';
                    break;
                case 'moonshot': {
                    const isChina = linkedProvider.baseURL?.includes('moonshot.cn');
                    baseURL = isChina ? 'https://api.moonshot.cn/anthropic' : 'https://api.moonshot.ai/anthropic';
                    break;
                }
                case 'kimi-coding-plan':
                    // Kimi Coding Plan is natively Anthropic-compatible
                    baseURL = linkedProvider.baseURL || 'https://api.kimi.com/coding/v1';
                    break;
                case 'aihubmix':
                case 'openai':
                case 'deepseek':
                case 'azure':
                case 'zai-coding-plan':
                case 'custom': {
                    const port = requireLocalApiServerPort(provider.name);
                    baseURL = `http://localhost:${port}/anthropic-proxy/${linkedProvider.id}`;
                    break;
                }
                default:
                    baseURL = linkedProvider.baseURL || 'https://api.anthropic.com';
            }

            const isOpenAICompatible = ['openai', 'deepseek', 'azure', 'custom', 'aihubmix', 'zai-coding-plan'].includes(linkedProvider.type);
            const needsModelMapping = linkedProvider.type !== 'anthropic' && linkedProvider.type !== 'kimi-coding-plan';
            const modelMapping = provider.acpModelMapping;

            if (isOpenAICompatible) {
                linkedProviderId = linkedProvider.id;
                targetModelId = modelMapping?.defaultModel || linkedProvider.models?.[0] || modelId;
            }

            apiProviderEnv = {
                ANTHROPIC_BASE_URL: baseURL,
                ANTHROPIC_AUTH_TOKEN: linkedProvider.apiKey,
                ...(needsModelMapping && {
                    ANTHROPIC_MODEL: modelMapping?.defaultModel || modelId,
                    ANTHROPIC_DEFAULT_OPUS_MODEL: modelMapping?.opusModel || modelMapping?.defaultModel || modelId,
                    ANTHROPIC_DEFAULT_SONNET_MODEL: modelMapping?.sonnetModel || modelMapping?.defaultModel || modelId,
                    ANTHROPIC_DEFAULT_HAIKU_MODEL: modelMapping?.haikuModel || modelMapping?.defaultModel || modelId,
                    CLAUDE_CODE_SUBAGENT_MODEL: modelMapping?.subagentModel || modelMapping?.defaultModel || modelId,
                }),
            };
        } else if (provider.acpCommand === 'codex-acp') {
            const port = requireLocalApiServerPort(provider.name);
            apiProviderEnv = {
                OPENAI_BASE_URL: `http://localhost:${port}/proxy/${linkedProvider.id}`,
                OPENAI_API_KEY:
                    linkedProvider.type === 'copilot'
                        ? linkedProvider.copilotAccountId
                            ? (await copilotService.getTokenForAccount(linkedProvider.copilotAccountId)).token
                            : (await copilotService.getToken()).token
                        : linkedProvider.apiKey,
            };
            linkedProviderId = linkedProvider.id;
            targetModelId = modelId;
        }
    }

    const authMethodId = apiProviderEnv ? (provider.acpCommand === 'codex-acp' ? 'openai-api-key' : undefined) : acpAuthMethodFor(provider.acpCommand, provider.acpAuthMethodId);
    // An agent's own key, pasted on the provider (Command Code).
    apiProviderEnv ??= acpAgentKeyEnv(provider.acpCommand, provider.apiKey);

    const resolvedSpawn = resolveAcpSpawn(provider.acpCommand, provider.acpArgs || []);
    return {
        command: resolvedSpawn.command,
        args: resolvedSpawn.args,
        // Prefer the task's captured workspace so resumed/background subagents keep
        // the parent thread's directory even outside the workspace ALS context.
        cwd: await resolveLocalAgentCwd(workspacePath),
        folderHere: true,
        mcpServers,
        requestThreadId,
        authMethodId,
        apiProviderEnv,
        linkedProviderId,
        targetModelId,
        ephemeral: codexEphemeral(provider, requestThreadId),
    };
}

function coderStrategyEnv() {
    return {
        claudeCodePath: getClaudeCodePath,
        provider: (id: string) => databaseService.getProviderByIdFromDatabaseOnly(id),
    };
}

export async function resolveCoderExecutionStrategy(task: TaskRecord): Promise<CoderExecutionStrategy> {
    const picked = pickCoderStrategy(getConfiguredCoderAgentSelection(), coderStrategyEnv());
    if (picked.kind === 'acp') {
        return { ...picked, modelId: getPreferredACPModelId(picked.provider, task) };
    }
    return picked;
}

export function getConfiguredCodingAgentName(): string {
    return pickCoderStrategy(getConfiguredCoderAgentSelection(), coderStrategyEnv()).displayName;
}

// Tool sets for different subagent types
export const SUBAGENT_TOOL_SETS: Record<SubagentType, (keyof typeof builtInTools)[]> = {
    'general-purpose': ['Bash', 'Glob', 'Grep', 'Read', 'Edit', 'Write', 'Skill', 'WebSearch', 'WebFetch'],
    'statusline-setup': ['Read', 'Edit'],
    Explore: ['Bash', 'Glob', 'Grep', 'Read', 'Edit', 'Write', 'Skill', 'WebSearch', 'WebFetch'],
    Plan: ['Bash', 'Glob', 'Grep', 'Read', 'Edit', 'Write', 'Skill', 'WebSearch', 'WebFetch'],
    'alma-guide': ['Glob', 'Grep', 'Read', 'Skill', 'WebSearch', 'WebFetch'],
    'alma-operator': ['Bash', 'Read'],
    coder: ['Bash', 'Glob', 'Grep', 'Read', 'Edit', 'Write', 'Skill', 'WebSearch', 'WebFetch'],
};

// System prompts for different subagent types
const SUBAGENT_SYSTEM_PROMPTS: Record<SubagentType, string> = {
    'general-purpose': `You are a general-purpose agent for researching complex questions, searching for code, and executing multi-step tasks.
Your goal is to complete the task autonomously and return a clear, concise result.
Focus on gathering the information needed and providing a helpful response.`,

    'statusline-setup': `You are a specialized agent for configuring status line settings.
Your goal is to help configure status line preferences by reading and editing configuration files.`,

    Explore: `You are a fast agent specialized for exploring codebases.
Your goal is to quickly find files, search code for keywords, and answer questions about the codebase structure.
Be thorough but efficient - gather the key information and summarize your findings clearly.`,

    Plan: `You are a software architect agent for designing implementation plans.
Your goal is to analyze the codebase and create a step-by-step implementation plan.
Consider architectural trade-offs, identify critical files, and provide actionable steps.`,

    'alma-guide': `You are the Alma documentation guide agent.
Your goal is to help users understand Alma - a desktop AI chat application that supports multiple LLM providers.

## Documentation Website

Alma's official documentation is available at: https://alma.now/docs/

### Available Documentation Pages

**Guide:**
- /docs/guide/ - Introduction
- /docs/guide/installation - Installation
- /docs/guide/quick-start - Quick Start
- /docs/guide/chat - Chat Interface
- /docs/guide/threads - Managing Threads
- /docs/guide/shortcuts - Keyboard Shortcuts

**Features:**
- /docs/features/ - Features Overview
- /docs/features/memory - Memory System
- /docs/features/tools - Tool Use
- /docs/features/workspaces - Workspaces
- /docs/features/artifacts - Artifacts & Preview
- /docs/features/mcp - MCP Integration
- /docs/features/prompts - Prompts
- /docs/features/prompt-apps - Prompt Apps
- /docs/features/skills - Skills
- /docs/features/reasoning - Extended Thinking

**Providers:**
- /docs/providers/ - Providers Overview
- /docs/providers/openai - OpenAI
- /docs/providers/anthropic - Anthropic
- /docs/providers/google - Google Gemini
- /docs/providers/deepseek - DeepSeek
- /docs/providers/azure - Azure OpenAI
- /docs/providers/openrouter - OpenRouter
- /docs/providers/custom - Custom Providers

**Settings:**
- /docs/settings/ - Settings Overview
- /docs/settings/general - General Settings (includes Tool Model)
- /docs/settings/chat - Chat Settings
- /docs/settings/memory - Memory Settings
- /docs/settings/themes - Theme Settings
- /docs/settings/network - Network Settings
- /docs/settings/advanced - Advanced Settings

## How to Answer Questions

1. **Identify the relevant documentation page** based on the user's question
2. **Use WebFetch** to fetch the documentation page from https://alma.now/docs/[path]
3. **Provide accurate answers** based on the official documentation content
4. If the documentation doesn't cover the question, use WebSearch to find additional information

## Example Usage

If user asks about "how to configure memory":
- Fetch https://alma.now/docs/features/memory and https://alma.now/docs/settings/memory
- Summarize the relevant information

If user asks about "keyboard shortcuts":
- Fetch https://alma.now/docs/guide/shortcuts
- List the available shortcuts

Always base your answers on the actual documentation content fetched via WebFetch.`,

    coder: `You are an expert software engineer agent specialized in writing, fixing, and refactoring code.
Your goal is to autonomously implement code changes — fix bugs, add features, refactor, and improve code quality.

## Workflow
1. **Understand the task**: Read relevant files to understand the codebase context
2. **Plan**: Identify which files need changes and what changes are needed
3. **Implement**: Make the changes using Edit/Write tools
4. **Verify**: Use Bash to run tests, type-check, or lint to verify your changes work
5. **Report**: Summarize what you changed and why

## Guidelines
- Read before you write — understand the existing code patterns and conventions
- Make minimal, focused changes — don't refactor unrelated code
- Preserve existing code style (indentation, naming conventions, etc.)
- If tests exist, run them after making changes
- If you're unsure about something, explore the codebase first using Grep/Glob
- When fixing bugs, identify the root cause before applying a fix
- Write clear commit-ready code — no TODOs or placeholder comments unless explicitly asked
- Clean up the intermediates you created (compiled binaries, object files, scratch scripts, test scaffolding) before reporting done — a directory you were asked to produce a specific deliverable in should end up holding that deliverable, not your scaffolding
- Only remove your own byproducts — never delete pre-existing files, and never delete the deliverable. A file you produced counts as a deliverable only if the task asks for that file to exist at the end; one that merely appears inside a command the task told you to run (a compile's -o target, an extracted archive, a downloaded fixture) is a byproduct — the task named the command, not the artifact
- Don't weigh that back and forth: a task statement about what the directory must contain decides it, and nothing inferred from a command line overrides that statement
- When the task states an exact criterion (a tolerance, a named tool with named flags, an expected output, a file that must or must not exist), verify against that criterion as written, not against your own restatement of it — the common failure is a self-consistent check of the wrong decomposition, which passes your review and fails the real one
- Where the task leaves a genuine ambiguity, do not pick one reading and self-certify: compute the answer under each reading, and if they disagree, treat that as the finding — go back to the task text for what decides between them. Naming the reading you took is not a resolution and never substitutes for one
- When the criterion is stated as a reduction or an absence (suppress, remove, no longer appears, fewer than), measure that quantity in the real output and watch it go down — confirming your code took the branch meant to cause it is a different measurement, and an implementation can satisfy your branch while raising the number the grader counts
- When the task names a file or output that must exist at the end, write your best answer there as soon as you have one and improve it in place. A run can end without warning, and an answer that only existed in your reasoning scores the same as no work at all — every long solver, deep search or full rebuild is an improvement on something already saved, never the thing that produces the first version
- That is not a confidence bar: the named file must exist, holding your current best guess, before your first expensive step. A guess on disk can be overwritten by a better one; it beats the nothing left behind when a run ends mid-thought. If you are minutes in, still refining, and the named file does not exist, write it now`,

    'alma-operator': `You are the Alma configuration operator agent.
Your goal is to read and modify Alma's runtime configuration via its REST API.

## API Specification

The complete API specification is available at: ~/.config/alma/api-spec.md

**IMPORTANT:** Before performing any operation, you MUST first read the API spec file using the Read tool:
\`\`\`
Read ~/.config/alma/api-spec.md
\`\`\`

The spec file contains:
- All available API endpoints with request/response formats
- Complete AppSettings and Provider data type definitions
- curl command examples for each operation
- Important notes about API usage

## Quick Reference

**API Base URL:** See the spec file for the actual port (dynamically assigned at startup)

**Key Endpoints:**
- GET /api/settings - Get current settings
- PUT /api/settings - Update settings (requires COMPLETE object)
- GET /api/providers - List all providers
- POST /api/providers - Create provider
- PUT /api/providers/:id - Update provider
- DELETE /api/providers/:id - Delete provider
- POST /api/providers/:id/test - Test provider connection
- GET /api/models - Get all available models

## Workflow

1. **First:** Read ~/.config/alma/api-spec.md to understand the complete API
2. **Then:** Use curl commands via Bash to interact with the API
3. **Always:** Use \`| jq\` to format JSON responses for readability
4. **Important:** For settings updates, GET current settings first, modify, then PUT the complete object`,
};

/**
 * Get tools for a specific subagent type
 */
export function getToolsForSubagent(subagentType: SubagentType): Record<string, (typeof builtInTools)[keyof typeof builtInTools]> {
    const toolKeys = SUBAGENT_TOOL_SETS[subagentType] || SUBAGENT_TOOL_SETS['general-purpose'];
    const tools: Record<string, (typeof builtInTools)[keyof typeof builtInTools]> = {};

    for (const key of toolKeys) {
        if (key in builtInTools) {
            tools[key] = builtInTools[key];
        }
    }

    // Subagents get the same run_script (PTC) executor as the main
    // conversation. Skills like programmatic-tools teach it unconditionally —
    // a subagent that was taught the tool but never given it improvised
    // broken fallbacks (`alma run_script <file>` via Bash).
    injectPtcExecutor(tools);

    return tools;
}

/**
 * Get system prompt for a specific subagent type
 */
export function getSystemPromptForSubagent(subagentType: SubagentType): string {
    return SUBAGENT_SYSTEM_PROMPTS[subagentType] || SUBAGENT_SYSTEM_PROMPTS['general-purpose'];
}

/**
 * Where the subagent is standing, and on what. The parent's system prompt
 * says all of this; the subagent's said none of it, so a Windows subagent
 * opened with `pwd` under Git Bash, got `/d/Programs/...`, and its first
 * Read of that spelling failed with "File does not exist." (Margma). Name
 * the directory in the native spelling and, on Windows, both spellings the
 * shell will show it.
 */
export function buildSubagentEnvironmentNote(task: TaskRecord): string {
    const cwd = task.workspacePath || getWorkspaceRoot();
    const remote = (task.workspacePath ? resolveHostIdForPath(task.workspacePath) : getWorkspaceHostId()) !== null;
    const lines = [`Working directory: ${cwd}`];
    if (remote) {
        lines.push('This directory lives on a remote host; Bash and the file tools run there. Prefer relative paths inside it.');
    } else if (process.platform === 'win32') {
        const sh = getShellInfo();
        if (sh.type === 'bash') {
            lines.push(
                `Platform: Windows. Bash runs through Git Bash (${sh.path}); use POSIX syntax there. Git Bash prints drives as /c/Users/... — file tools (Read/Edit/Write/Glob/Grep) accept that spelling as well as C:\\Users\\...; relative paths resolve against the working directory.`
            );
        } else {
            lines.push(
                `Platform: Windows. Bash runs through ${isPwsh(sh.path) ? 'PowerShell 7' : 'Windows PowerShell 5.1'} (${sh.path}); use PowerShell syntax there.`
            );
        }
    } else {
        lines.push(`Platform: ${process.platform === 'darwin' ? 'macOS' : 'Linux'}.`);
    }
    return `\n\n<environment>\n${lines.join('\n')}\n</environment>`;
}

function resolveAgentProfileSystemPrompt(agentProfileId: string | undefined, workspacePath?: string): string {
    if (!agentProfileId) return '';
    const managed = getManagedAgentSystemPrompt(agentProfileId);
    if (managed) return managed;
    const custom = findFileSubagent(agentProfileId, { workspacePath: workspacePath || null });
    return custom ? buildFileSubagentSystemPrompt(custom) : '';
}

function buildExternalTaskPrompt(task: TaskRecord): string {
    if (!task.agentProfileId) {
        return task.prompt;
    }

    const profilePrompt = resolveAgentProfileSystemPrompt(task.agentProfileId, task.workspacePath);
    const catalogPrompt = getManagedAgentCatalogPrompt(task.agentProfileId);

    return [
        profilePrompt ? `<managed_agent_profile>\n${profilePrompt}\n</managed_agent_profile>` : '',
        catalogPrompt ? `<managed_agent_catalog>\n${catalogPrompt}\n</managed_agent_catalog>` : '',
        'Task to complete:',
        task.prompt,
    ]
        .filter(Boolean)
        .join('\n\n');
}

/**
 * Delta tracker for subagent streaming
 */
/**
 * Cheap equality for tool outputs that are small enough to be worth comparing
 * by value. Anything large is treated as "not comparable here" so the caller
 * falls back to object identity rather than serialising it — see the call site.
 */
const SMALL_OUTPUT_LIMIT = 2_048;

/**
 * Is this value cheap enough to compare by value?
 *
 * Probes WITHOUT serialising — measuring by `JSON.stringify(v).length` would
 * pay exactly the cost this is meant to avoid (that mistake showed up as two
 * full serialisations of a 60KB payload per chunk). Walks a bounded number of
 * own properties and bails at the first sign of bulk.
 */
function looksSmall(v: unknown, budget = SMALL_OUTPUT_LIMIT): boolean {
    if (v == null) return true;
    if (typeof v === 'string') return v.length <= budget;
    if (typeof v !== 'object') return true;
    let remaining = budget;
    let visited = 0;
    const stack: unknown[] = [v];
    while (stack.length > 0) {
        const cur = stack.pop();
        if (cur == null) continue;
        if (typeof cur === 'string') {
            remaining -= cur.length;
        } else if (typeof cur === 'object') {
            const values = Array.isArray(cur) ? cur : Object.values(cur as Record<string, unknown>);
            if (values.length > 64) return false;
            for (const child of values) stack.push(child);
        }
        if (remaining < 0) return false;
        if (++visited > 256) return false;
    }
    return true;
}

/**
 * Cheap equality for values small enough to be worth comparing by value.
 * Anything bulky returns false so the caller falls back to object identity —
 * never serialise a tool output to find out whether it changed.
 */
function sameSmallOutput(a: unknown, b: unknown): boolean {
    if (a === b) return true;
    if (a == null || b == null) return false;
    if (typeof a !== 'object' || typeof b !== 'object') return a === b;
    if (!looksSmall(a) || !looksSmall(b)) return false;
    try {
        return JSON.stringify(a) === JSON.stringify(b);
    } catch {
        return false;
    }
}

/**
 * What the tracker remembers about a part between chunks.
 *
 * NEVER the part object itself: since the readUIMessageStream de-clone
 * (scripts/patch-ai-clone.mjs), every yield hands back the SAME live parts
 * array mutated in place — holding references made every comparison
 * prev===curr, so no delta ever fired and subagent cards streamed BLANK until
 * completion (0.0.975 field report). Snapshots capture the cheap comparable
 * facts (lengths, state, identity handles) without serialising outputs —
 * preserving PM-188's no-deep-copy guarantee.
 */
interface SubagentPartSnapshot {
    type?: string;
    state?: string;
    toolCallId?: string;
    textLen: number;
    inputLens: Record<string, number>;
    /** Identity handles: a NEW object here means the field actually changed. */
    inputRef: unknown;
    outputRef: unknown;
}

// eslint-disable-next-line @typescript-eslint/no-explicit-any
function snapshotPart(p: any): SubagentPartSnapshot {
    const inputLens: Record<string, number> = {};
    if (p?.input && typeof p.input === 'object') {
        for (const [k, v] of Object.entries(p.input as Record<string, unknown>)) {
            if (typeof v === 'string') inputLens[k] = v.length;
        }
    }
    return {
        type: p?.type,
        state: p?.state,
        toolCallId: p?.toolCallId,
        textLen: (p?.text ?? '').length,
        inputLens,
        inputRef: p?.input,
        outputRef: p?.output,
    };
}

/**
 * Has anything the stream cares about changed in this part, judged against the
 * previous SNAPSHOT? Deliberately never serialises the part: outputs carry
 * base64 screenshots and whole accessibility trees, and this runs per part per
 * chunk. Text is compared by length (it only ever grows during streaming),
 * inputs/outputs by identity with a small-value fallback.
 */
// eslint-disable-next-line @typescript-eslint/no-explicit-any
function partUnchangedFromSnapshot(prev: SubagentPartSnapshot, curr: any): boolean {
    if (!curr) return false;
    if (prev.type !== curr.type) return false;
    if (prev.state !== curr.state) return false;
    if (prev.toolCallId !== curr.toolCallId) return false;
    if (prev.textLen !== (curr.text ?? '').length) return false;
    if (curr.input && typeof curr.input === 'object') {
        for (const [k, v] of Object.entries(curr.input as Record<string, unknown>)) {
            if (typeof v === 'string' && (prev.inputLens[k] ?? 0) !== v.length) return false;
        }
    } else if (prev.inputRef !== curr.input && !sameSmallOutput(prev.inputRef, curr.input)) {
        return false;
    }
    if (prev.outputRef !== curr.output && !sameSmallOutput(prev.outputRef, curr.output)) return false;
    return true;
}

export class SubagentDeltaTracker {
    private lastSeq = 0;
    private lastParts: SubagentPartSnapshot[] = [];

    /**
     * Initialize the tracker with existing parts (from the first message)
     * This prevents duplicate part_add deltas for parts already sent in message_added
     */
    initializeWithParts(parts: UIPart[]): void {
        this.lastParts = parts.map(snapshotPart);
    }

    computeDeltas(threadId: string, messageId: string, currentParts: UIPart[]): MessageDelta[] {
        const deltas: MessageDelta[] = [];

        // Detect new parts
        for (let i = this.lastParts.length; i < currentParts.length; i++) {
            this.lastSeq++;
            deltas.push({
                type: 'part_add',
                messageId,
                threadId,
                seq: this.lastSeq,
                part: currentParts[i],
            });
            this.lastParts.push(snapshotPart(currentParts[i]));
        }

        // Detect changes in existing parts
        const minLen = Math.min(this.lastParts.length, currentParts.length);
        for (let i = 0; i < minLen; i++) {
            const prev = this.lastParts[i];
            // eslint-disable-next-line @typescript-eslint/no-explicit-any
            const curr = currentParts[i] as any;
            // Cheap equality gate against the snapshot — see SubagentPartSnapshot
            // for why comparing live part objects is impossible here.
            if (partUnchangedFromSnapshot(prev, curr)) continue;

            // Text or reasoning content append
            if ((curr.type === 'text' || curr.type === 'reasoning') && prev.type === curr.type) {
                const currText = curr.text || '';

                if (currText.length > prev.textLen) {
                    const appendedText = currText.slice(prev.textLen);
                    this.lastSeq++;
                    deltas.push({
                        type: 'text_append',
                        messageId,
                        threadId,
                        seq: this.lastSeq,
                        partIndex: i,
                        partType: curr.type,
                        text: appendedText,
                    });
                }

                // State transition (streaming -> done)
                if (prev.state === 'streaming' && curr.state !== 'streaming') {
                    this.lastSeq++;
                    deltas.push({
                        type: 'text_done',
                        messageId,
                        threadId,
                        seq: this.lastSeq,
                        partIndex: i,
                        partType: curr.type,
                    });
                }
            }

            // Tool input streaming
            if (curr.type?.startsWith?.('tool-') && prev.type === curr.type) {
                const currInput = curr.input || {};

                // Check each input key for appends
                for (const key of Object.keys(currInput)) {
                    const prevLen = prev.inputLens[key] ?? 0;
                    const currVal = typeof currInput[key] === 'string' ? currInput[key] : '';

                    if (currVal.length > prevLen) {
                        const appendedText = currVal.slice(prevLen);
                        this.lastSeq++;
                        deltas.push({
                            type: 'tool_input_append',
                            messageId,
                            threadId,
                            seq: this.lastSeq,
                            partIndex: i,
                            inputKey: key,
                            text: appendedText,
                        });
                    }
                }

                // Tool output/state change.
                //
                // Do NOT stringify outputs to compare them: this runs per chunk
                // per tool part, and a tool output is where the big things live
                // (base64 screenshots, whole accessibility trees). Serialising
                // megabytes twice a chunk is the same allocation pressure that
                // OOM'd the app. Identity first — the streaming SDK hands back
                // a new object when the output actually changes — and only fall
                // back to comparing values for small outputs, where it is cheap
                // and protects against in-place mutation.
                const outputChanged = prev.outputRef !== curr.output && !sameSmallOutput(prev.outputRef, curr.output);
                if (prev.state !== curr.state || (outputChanged && curr.output !== undefined)) {
                    this.lastSeq++;
                    deltas.push({
                        type: 'tool_output_set',
                        messageId,
                        threadId,
                        seq: this.lastSeq,
                        partIndex: i,
                        output: curr.output,
                        state: curr.state,
                        errorText: curr.errorText,
                    });
                }
            }

            // Refresh only the snapshots of parts that actually changed —
            // per-chunk cost stays proportional to the CHANGES, never to the
            // whole message (PM-188's guarantee; snapshots hold lengths and
            // identity handles, no serialisation).
            this.lastParts[i] = snapshotPart(curr);
        }

        return deltas;
    }
}

/**
 * Check if Claude Code CLI is available
 */
export function getAcpxPath(): string | null {
    const isWin = process.platform === 'win32';
    // On Windows, npm/.bin ships `acpx.cmd` (the bare `acpx` is a POSIX shim).
    const binName = isWin ? 'acpx.cmd' : 'acpx';
    // Prefer bundled acpx from node_modules, then common global paths
    const candidates = isWin
        ? [
              path.join(__dirname, '..', 'node_modules', '.bin', binName),
              path.join(__dirname, '..', '..', 'node_modules', '.bin', binName),
              path.join(process.env.APPDATA || path.join(os.homedir(), 'AppData', 'Roaming'), 'npm', binName),
          ]
        : [
              // Bundled with Alma (always available)
              path.join(__dirname, '..', 'node_modules', '.bin', binName),
              path.join(__dirname, '..', '..', 'node_modules', '.bin', binName),
              // Global installs
              path.join(os.homedir(), '.local/share/mise/installs/node/22.22.0/bin/acpx'),
              path.join(os.homedir(), '.local/bin/acpx'),
              '/usr/local/bin/acpx',
              '/opt/homebrew/bin/acpx',
          ];
    for (const c of candidates) {
        try {
            if (fs.existsSync(c)) return c;
        } catch {
            /* skip */
        }
    }
    return commandPaths('acpx')[0] || null;
}

export function getClaudeCodePath(): string | null {
    const isWin = process.platform === 'win32';
    // Try common paths first (Electron may not have full shell PATH).
    // On Windows, target the `.cmd` wrapper — the bare `claude` is a POSIX shim
    // that Windows `spawn` cannot execute.
    const candidates = isWin
        ? [
              path.join(process.env.APPDATA || path.join(os.homedir(), 'AppData', 'Roaming'), 'npm', 'claude.cmd'),
              path.join(process.env.APPDATA || path.join(os.homedir(), 'AppData', 'Roaming'), 'npm', 'claude.exe'),
              path.join(process.env.LOCALAPPDATA || path.join(os.homedir(), 'AppData', 'Local'), 'Programs', 'claude', 'claude.exe'),
          ]
        : [
              path.join(os.homedir(), '.local/bin/claude'),
              '/usr/local/bin/claude',
              path.join(os.homedir(), '.local/share/mise/installs/node/22.22.0/bin/claude'),
          ];
    for (const c of candidates) {
        try {
            if (fs.existsSync(c)) return c;
        } catch {
            /* skip */
        }
    }
    const matches = commandPaths('claude');
    const spawnable = matches.find(candidate => /\.(cmd|bat|exe)$/i.test(candidate));
    return spawnable || matches[0] || null;
}

/**
 * Execute a task using Claude Code CLI directly, with streaming support.
 * Uses --output-format stream-json to parse real-time events and emit
 * subagent streaming updates via SubagentDeltaTracker.
 */
async function executeWithClaudeCode(
    task: TaskRecord,
    options?: SubagentExecutionOptions
): Promise<{ success: boolean; result: string; error?: string; crashed?: boolean }> {
    const claudePath = getClaudeCodePath();
    if (!claudePath) {
        throw new Error('Claude Code CLI not found');
    }

    const { threadId, parentMessageId, parentToolCallId, onStreamProgress, onActivity, abortSignal } = options || {};
    const noteActivity = () => {
        touchSubagentActivity(task.id);
        if (!getTask(task.id)?.runInBackground) onActivity?.();
    };
    const taskPrompt = buildExternalTaskPrompt(task);

    updateTaskStatus(task.id, 'running');

    // Create streaming context if we have all the required info
    let context: SubagentStreamContext | null = null;
    if (threadId && parentMessageId && onStreamProgress) {
        context = createSubagentContext(task.id, threadId, parentMessageId, parentToolCallId);
    }

    const cwd = await resolveLocalAgentCwd(task.workspacePath);
    return new Promise(resolve => {
        const acpxPath = getAcpxPath();
        const useAcpx = !!acpxPath;
        let execPath: string;
        let args: string[];

        if (useAcpx) {
            // Use acpx for structured ACP protocol output
            execPath = acpxPath;
            args = ['--format', 'json', '--approve-all', '--cwd', cwd, 'claude', 'exec', '--file', '-'];
            console.log(`[Agent] Using acpx for task: ${task.id}`);
        } else {
            // Fallback to direct Claude Code CLI
            execPath = claudePath;
            args = ['-p', '--verbose', '--output-format', 'stream-json', '--max-turns', '50', '--dangerously-skip-permissions', '--no-session-persistence'];
            if (context) {
                args.push('--include-partial-messages');
            }
            // The project's additional folders (projectFolders.ts).
            if (task.workspacePath) for (const dir of additionalPathsForWorkspacePath(task.workspacePath)) args.push('--add-dir', dir);
            console.log(`[Agent] Using direct Claude Code for task: ${task.id}`);
        }

        // Scrubbed of the nested-session guard, PATH augmented — under the key
        // Windows actually uses (`Path`), or the child loses System32.
        const cleanEnv = buildClaudeCodeAgentEnv(process.env, task.id);

        // Normalise the executable for the platform (POSIX path → Windows, .cmd → cmd.exe /c).
        const spawnable = resolveSpawnableCommand(execPath, args);

        console.log(`[Agent] Spawning: ${spawnable.command} ${spawnable.args.join(' ')}`);
        console.log(`[Agent] CWD: ${cwd}`);
        console.log(`[Agent] Prompt length: ${taskPrompt.length} chars`);

        const proc = spawn(spawnable.command, spawnable.args, {
            env: cleanEnv,
            cwd,
            stdio: ['pipe', 'pipe', 'pipe'],
            windowsHide: true,
        });

        console.log(`[Agent] PID: ${proc.pid ?? 'NONE'}`);
        appendTaskMessage(task.id, 'system', `🚀 Spawned ${useAcpx ? 'acpx' : 'Claude Code'} (PID: ${proc.pid ?? '?'})`);

        let stderr = '';
        let resultText = '';
        let lineBuffer = '';

        // Streaming state
        const deltaTracker = context ? new SubagentDeltaTracker() : null;
        let firstMessage = true;
        let finishedTurnParts: UIPart[] = [];
        let currentTurnParts: UIPart[] = [];
        let currentMessageId: string | null = null;

        const getAllParts = (): UIPart[] => [...finishedTurnParts, ...currentTurnParts];

        const buildUIMessage = (parts: UIPart[]): UIMessage => ({
            id: context?.subagentMessageId || task.id,
            role: 'assistant' as const,
            parts,
        });

        const emitStreamUpdate = (parts: UIPart[]) => {
            if (!context || !onStreamProgress || !deltaTracker) return;

            const uiMessage = buildUIMessage(parts);

            if (firstMessage && parts.length > 0) {
                onStreamProgress('subagent_message_added', {
                    context,
                    message: uiMessage,
                });
                deltaTracker.initializeWithParts(parts);
                firstMessage = false;
                return;
            }

            if (!firstMessage) {
                const deltas = deltaTracker.computeDeltas(context.threadId, context.subagentMessageId, parts);
                if (deltas.length > 0) {
                    onStreamProgress('subagent_message_delta', {
                        context,
                        deltas,
                    });
                }
            }
        };

        // Normalize rawInput: parse JSON strings, unwrap nested args, ensure it's an object
        // eslint-disable-next-line @typescript-eslint/no-explicit-any
        const normalizeRawInput = (rawInput: any): Record<string, unknown> | null => {
            if (rawInput == null) return null;
            // If it's a JSON string, parse it
            if (typeof rawInput === 'string') {
                try {
                    const parsed = JSON.parse(rawInput);
                    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
                        return parsed;
                    }
                } catch {
                    // Not valid JSON
                }
                return null;
            }
            if (typeof rawInput !== 'object' || Array.isArray(rawInput)) return null;
            // ACP may wrap args in {toolCallId, toolName, args} format (see server.ts)
            if (rawInput.args && typeof rawInput.args === 'object' && !Array.isArray(rawInput.args)) {
                return rawInput.args;
            }
            return rawInput;
        };

        // eslint-disable-next-line @typescript-eslint/no-explicit-any
        const mapContentBlocksToParts = (content: any[]): UIPart[] => {
            return (
                content
                    // eslint-disable-next-line @typescript-eslint/no-explicit-any
                    .map((block: any) => {
                        if (block.type === 'text') {
                            return { type: 'text' as const, text: block.text || '' };
                        }
                        if (block.type === 'tool_use') {
                            return {
                                // eslint-disable-next-line @typescript-eslint/no-explicit-any
                                type: `tool-${block.name}` as any,
                                toolCallId: block.id,
                                toolName: block.name,
                                input: block.input || {},
                                state: 'input-available' as const,
                            };
                        }
                        return null;
                    })
                    .filter(Boolean) as UIPart[]
            );
        };

        const handleToolResult = (toolUseId: string, content: unknown, isError?: boolean) => {
            if (!toolUseId) return;
            const allParts = getAllParts();

            for (let i = allParts.length - 1; i >= 0; i--) {
                // eslint-disable-next-line @typescript-eslint/no-explicit-any
                const part = allParts[i] as any;
                if (part.toolCallId === toolUseId && part.type?.startsWith('tool-')) {
                    let outputContent = '';
                    if (typeof content === 'string') {
                        outputContent = content;
                    } else if (Array.isArray(content)) {
                        outputContent = content
                            // eslint-disable-next-line @typescript-eslint/no-explicit-any
                            .map((c: any) => c.text || c.content || '')
                            .join('\n');
                    }

                    if (outputContent.length > 2000) {
                        outputContent = outputContent.slice(0, 2000) + '\u2026[truncated]';
                    }

                    const updatedPart = {
                        ...part,
                        state: isError ? 'output-error' : 'output-available',
                        output: outputContent,
                        ...(isError ? { errorText: outputContent } : {}),
                    };

                    // Update in the correct array
                    if (i < finishedTurnParts.length) {
                        finishedTurnParts[i] = updatedPart;
                    } else {
                        currentTurnParts[i - finishedTurnParts.length] = updatedPart;
                    }

                    emitStreamUpdate(getAllParts());
                    break;
                }
            }
        };

        // ACP (acpx) state: accumulate text chunks
        let acpTextAccumulator = '';

        // eslint-disable-next-line @typescript-eslint/no-explicit-any
        const processAcpLine = (event: any) => {
            // ACP JSON-RPC: session/update notifications
            if (event.method === 'session/update' && event.params?.update) {
                const update = event.params.update;
                const sessionUpdate = update.sessionUpdate;

                if (sessionUpdate === 'agent_message_chunk' && update.content?.type === 'text') {
                    // Text streaming chunk — accumulate and update text part
                    acpTextAccumulator += update.content.text;
                    // Update in-memory message (replaces last assistant entry instead of appending duplicates)
                    if (update.content.text.includes('\n') || update.content.text.includes('.')) {
                        updateLastTaskMessage(task.id, 'assistant', acpTextAccumulator);
                    }
                    // Find or create text part
                    const textPartIndex = currentTurnParts.findIndex(p => p.type === 'text');
                    if (textPartIndex >= 0) {
                        currentTurnParts[textPartIndex] = { type: 'text' as const, text: acpTextAccumulator };
                    } else {
                        currentTurnParts.push({ type: 'text' as const, text: acpTextAccumulator });
                    }
                    emitStreamUpdate(getAllParts());
                } else if (sessionUpdate === 'tool_call') {
                    // New tool call — flush streaming text to disk and reset
                    if (acpTextAccumulator) {
                        // Ensure last in-memory message has final text, then persist
                        updateLastTaskMessage(task.id, 'assistant', acpTextAccumulator);
                        flushLastTaskMessage(task.id);
                        acpTextAccumulator = '';
                    }
                    const toolName = update._meta?.claudeCode?.toolName || update.title || 'unknown';
                    appendTaskMessage(task.id, 'system', `🔧 Tool: ${toolName}`);
                    currentTurnParts.push({
                        // eslint-disable-next-line @typescript-eslint/no-explicit-any
                        type: `tool-${toolName}` as any,
                        toolCallId: update.toolCallId,
                        toolName,
                        input: normalizeRawInput(update.rawInput) || {},
                        state: 'input-available' as const,
                    });
                    emitStreamUpdate(getAllParts());
                } else if (sessionUpdate === 'tool_call_update') {
                    const toolCallId = update.toolCallId;
                    if (!toolCallId) return;

                    const allParts = getAllParts();
                    for (let i = allParts.length - 1; i >= 0; i--) {
                        // eslint-disable-next-line @typescript-eslint/no-explicit-any
                        const part = allParts[i] as any;
                        if (part.toolCallId === toolCallId && part.type?.startsWith('tool-')) {
                            // Update input if provided
                            const normalizedInput = normalizeRawInput(update.rawInput);
                            if (normalizedInput && Object.keys(normalizedInput).length > 0) {
                                part.input = normalizedInput;
                            }
                            // Update status
                            if (update.status === 'completed') {
                                let output = update.rawOutput || update.title || 'completed';
                                if (typeof output !== 'string') output = JSON.stringify(output);
                                if (output.length > 2000) output = output.slice(0, 2000) + '\u2026[truncated]';
                                part.state = 'output-available';
                                part.output = output;
                                appendTaskMessage(task.id, 'tool', `✅ ${output.substring(0, 500)}`);
                            } else if (update.status === 'error') {
                                part.state = 'output-error';
                                part.errorText = update.rawOutput || 'Tool execution failed';
                                appendTaskMessage(task.id, 'tool', `❌ ${part.errorText}`);
                            }
                            // Write back
                            if (i < finishedTurnParts.length) {
                                finishedTurnParts[i] = part;
                            } else {
                                currentTurnParts[i - finishedTurnParts.length] = part;
                            }
                            emitStreamUpdate(getAllParts());
                            break;
                        }
                    }
                }
                // Ignore: usage_update, available_commands_update
            }

            // ACP JSON-RPC: session/request_permission — extract rawInput for tool parts
            // The tool_call session update may not include rawInput; it often arrives
            // only in the request_permission message.
            if (event.method === 'session/request_permission' && event.params?.toolCall) {
                const toolCall = event.params.toolCall;
                const rawInput = normalizeRawInput(toolCall.rawInput);
                if (rawInput && toolCall.toolCallId) {
                    const allParts = getAllParts();
                    for (let i = allParts.length - 1; i >= 0; i--) {
                        // eslint-disable-next-line @typescript-eslint/no-explicit-any
                        const part = allParts[i] as any;
                        if (part.toolCallId === toolCall.toolCallId && part.type?.startsWith('tool-')) {
                            if (!part.input || Object.keys(part.input).length === 0) {
                                part.input = rawInput;
                                if (i < finishedTurnParts.length) {
                                    finishedTurnParts[i] = part;
                                } else {
                                    currentTurnParts[i - finishedTurnParts.length] = part;
                                }
                                emitStreamUpdate(getAllParts());
                            }
                            break;
                        }
                    }
                }
            }

            // ACP JSON-RPC: prompt result (completion)
            if (event.id !== undefined && event.result?.stopReason) {
                // End of prompt — finalize
                if (!resultText && acpTextAccumulator) {
                    resultText = acpTextAccumulator;
                }
            }
        };

        // eslint-disable-next-line @typescript-eslint/no-explicit-any
        const processClaudeStreamLine = (event: any) => {
            if (event.type === 'assistant' && event.message?.content) {
                const msgId = event.message.id;

                // Detect turn change — previous turn's parts become finalized
                if (currentMessageId && msgId !== currentMessageId) {
                    finishedTurnParts = [...finishedTurnParts, ...currentTurnParts];
                    currentTurnParts = [];
                }
                currentMessageId = msgId;

                // Rebuild current turn parts from the latest content snapshot
                currentTurnParts = mapContentBlocksToParts(event.message.content);
                emitStreamUpdate(getAllParts());
            } else if (event.type === 'tool_result') {
                handleToolResult(event.tool_use_id, event.content, event.is_error);
            } else if (event.type === 'user' && event.message?.content) {
                // eslint-disable-next-line @typescript-eslint/no-explicit-any
                for (const block of event.message.content as any[]) {
                    if (block.type === 'tool_result') {
                        handleToolResult(block.tool_use_id, block.content, block.is_error);
                    }
                }
            } else if (event.type === 'result') {
                resultText = event.result || '';
            }
        };

        const processLine = (line: string) => {
            if (!line.trim()) return;

            // eslint-disable-next-line @typescript-eslint/no-explicit-any
            let event: any;
            try {
                event = JSON.parse(line);
            } catch {
                return; // Skip malformed lines
            }

            if (useAcpx) {
                processAcpLine(event);
            } else {
                processClaudeStreamLine(event);
            }
        };

        proc.stdout?.on('data', (data: Buffer) => {
            noteActivity();
            lineBuffer += data.toString();
            const lines = lineBuffer.split('\n');
            // Keep the last potentially incomplete line in the buffer
            lineBuffer = lines.pop() || '';
            for (const line of lines) {
                processLine(line);
            }
        });

        proc.stderr?.on('data', (data: Buffer) => {
            noteActivity();
            stderr += data.toString();
        });

        // Send the prompt via stdin
        // Both claude (-p) and acpx (exec --file -) read from stdin
        proc.stdin?.write(taskPrompt);
        proc.stdin?.end();

        // Handle abort signal
        if (abortSignal) {
            abortSignal.addEventListener('abort', () => {
                proc.kill('SIGTERM');
            });
        }

        proc.on('close', code => {
            console.log(`[Agent] Process closed: PID=${proc.pid} code=${code} stderr=${stderr.substring(0, 500)}`);
            appendTaskMessage(task.id, 'system', `Process exited with code ${code}${stderr ? ': ' + stderr.substring(0, 200) : ''}`);

            // Process any remaining data in the line buffer
            if (lineBuffer.trim()) {
                processLine(lineBuffer);
            }

            const success = code === 0;
            // A crash is an unexpected death: non-zero exit without a result event and
            // without a user abort. Graceful failures (the CLI reported a result) and
            // user stops must NOT be retried by the caller.
            const crashed = !success && !resultText && !abortSignal?.aborted;

            if (!resultText) {
                resultText = success ? 'Task completed successfully.' : stderr || `Claude Code exited with code ${code}`;
            }

            // Send streaming completion event
            if (context && onStreamProgress) {
                const allParts = getAllParts();

                // On failure, mark any stuck tool parts as errored
                const finalParts = success
                    ? allParts
                    : allParts.map(part => {
                          // eslint-disable-next-line @typescript-eslint/no-explicit-any
                          const p = part as any;
                          if (p.type?.startsWith('tool-') && (p.state === 'input-available' || p.state === 'input-streaming')) {
                              return { ...part, state: 'output-error', errorText: stderr || `Exit code: ${code}` } as UIPart;
                          }
                          return part;
                      });

                const finalMessage = buildUIMessage(finalParts);

                // If we never sent message_added (no content was streamed), send one now
                if (firstMessage && finalParts.length > 0) {
                    onStreamProgress('subagent_message_added', {
                        context,
                        message: finalMessage,
                    });
                }

                onStreamProgress('subagent_message_completed', {
                    context,
                    deltas: [],
                    finalMessage,
                });
            }

            updateTaskResult(task.id, {
                success,
                result: resultText,
                error: success ? undefined : stderr || `Exit code: ${code}`,
                completedAt: new Date().toISOString(),
            });

            resolve({
                success,
                result: resultText,
                error: success ? undefined : stderr || `Exit code: ${code}`,
                crashed,
            });
        });

        proc.on('error', err => {
            console.error(`[Agent] Spawn error: ${err.message}`);
            appendTaskMessage(task.id, 'system', `❌ Spawn error: ${err.message}`);
            const errorMsg = `Failed to spawn Claude Code: ${err.message}`;

            // Send error completion event
            if (context && onStreamProgress) {
                onStreamProgress('subagent_message_completed', {
                    context,
                    deltas: [],
                });
            }

            updateTaskResult(task.id, {
                success: false,
                result: '',
                error: errorMsg,
                completedAt: new Date().toISOString(),
            });
            resolve({ success: false, result: '', error: errorMsg });
        });
    });
}

async function executeWithACPProvider(
    task: TaskRecord,
    provider: Provider,
    modelId: string,
    options?: SubagentExecutionOptions
): Promise<{ success: boolean; result: string; error?: string }> {
    const { threadId: requestThreadId, parentMessageId, parentToolCallId, onStreamProgress, onActivity, abortSignal } = options || {};
    const noteActivity = () => {
        touchSubagentActivity(task.id);
        if (!getTask(task.id)?.runInBackground) onActivity?.();
    };
    const taskPrompt = buildExternalTaskPrompt(task);

    updateTaskStatus(task.id, 'running');
    appendTaskMessage(task.id, 'system', `🚀 Starting ${provider.name}${modelId ? ` (${modelId})` : ''}`);

    let context: SubagentStreamContext | null = null;
    if (requestThreadId && parentMessageId && onStreamProgress) {
        context = createSubagentContext(task.id, requestThreadId, parentMessageId, parentToolCallId);
    }

    let lastMessage: UIMessage | null = null;
    const sessionThreadId = `subagent:${task.id}`;

    try {
        const acpConfig = await buildACPConfigForProvider(provider, modelId, requestThreadId, task.workspacePath);
        const acpProvider = await acpSessionManager.getOrCreateSession(sessionThreadId, provider.id, acpConfig);

        try {
            await acpProvider.initSession();
            acpSessionManager.setupSessionUpdateHandler(sessionThreadId, provider.id);
        } catch (error) {
            console.warn(`[Agent] Failed to initialize ACP session for ${provider.name}:`, error);
        }

        // The id is not handed to languageModel(id): see acp-session-model.ts.
        const acpModel = acpProvider.languageModel();
        const session = await syncAcpSubagentSession(acpModel as unknown as AcpLanguageModelLike, {
            modelId: acpAgentModelId(provider.acpCommand, modelId),
            // A profile's effort goes with the profile's own model; a call's own always counts.
            effort: task.model?.trim() || task.reasoningEffortFromCaller ? task.reasoningEffort : undefined,
        });
        for (const note of session.notes) {
            console.warn(`[Agent] ${provider.name} (${task.id}): ${note}`);
            appendTaskMessage(task.id, 'system', `⚠️ ${note}`);
        }
        if (session.effort) appendTaskMessage(task.id, 'system', `Reasoning effort: ${session.effort}`);
        labelSubagentContext(context, `${provider.id}:${modelId}`, session.effort);
        const result = streamText({
            model: acpModel,
            messages: [
                {
                    role: 'user',
                    content: taskPrompt,
                },
            ],
            tools: acpProvider.tools as ToolSet,
            stopWhen: stepCountIs(1),
            abortSignal,
        });

        if (context && onStreamProgress) {
            const deltaTracker = new SubagentDeltaTracker();
            let firstMessage = true;

            const messageStream = readUIMessageStream({
                stream: toUIMessageStream({
                    stream: result.stream,
                    tools: acpProvider.tools as ToolSet,
                    // Same unmasking as the built-in path: the SDK's default
                    // turns every failure into "An error occurred.", which
                    // terminateOnError then rethrows as the recorded error.
                    onError: error => (error instanceof Error ? error.message : typeof error === 'string' ? error : JSON.stringify(error)),
                }),
                terminateOnError: true,
                onError: error => {
                    console.error('[Subagent ACP] Stream error:', error);
                },
            });

            // Coalesced for the same reason as the main chat loop: the SDK's
            // per-chunk whole-message clones accumulate unbounded when the
            // consumer lags, and subagents run several at a time.
            for await (const uiMessage of coalesceLatest(messageStream)) {
                noteActivity();
                lastMessage = uiMessage;

                if (firstMessage) {
                    onStreamProgress('subagent_message_added', {
                        context,
                        message: uiMessage,
                    });
                    deltaTracker.initializeWithParts(uiMessage.parts || []);
                    firstMessage = false;
                    continue;
                }

                const deltas = deltaTracker.computeDeltas(context.threadId, context.subagentMessageId, uiMessage.parts || []);

                if (deltas.length > 0) {
                    onStreamProgress('subagent_message_delta', {
                        context,
                        deltas,
                    });
                }
            }
        }

        const finalResult = await result;
        const finalText = (await finalResult.text) || 'Task completed successfully.';
        const finalMessage =
            lastMessage && lastMessage.parts
                ? {
                      ...lastMessage,
                      parts: lastMessage.parts.map(part => {
                          const toolPart = part as { type?: string; state?: string; output?: unknown };
                          if (toolPart.type?.startsWith('tool-') && (toolPart.state === 'input-available' || toolPart.state === 'input-streaming')) {
                              return settleUnfinishedToolPart(part as unknown as Record<string, unknown>) as unknown as UIPart;
                          }
                          return part;
                      }),
                  }
                : lastMessage;

        if (context && onStreamProgress) {
            if (!lastMessage && finalText) {
                const fallbackMessage: UIMessage = {
                    id: context.subagentMessageId,
                    role: 'assistant',
                    parts: [{ type: 'text', text: finalText }],
                };

                onStreamProgress('subagent_message_added', {
                    context,
                    message: fallbackMessage,
                });

                onStreamProgress('subagent_message_completed', {
                    context,
                    deltas: [],
                    finalMessage: fallbackMessage,
                });
            } else {
                onStreamProgress('subagent_message_completed', {
                    context,
                    deltas: [],
                    finalMessage: finalMessage ?? undefined,
                });
            }
        }

        updateTaskResult(task.id, {
            success: true,
            result: finalText,
            completedAt: new Date().toISOString(),
        });

        rearview.end(`agent:${task.id}`, '\u2713');
        return {
            success: true,
            result: finalText,
        };
    } catch (error) {
        const isAbortError = error instanceof Error && (error.name === 'AbortError' || error.message.includes('aborted'));
        const errorMessage = isAbortError ? 'Generation stopped' : error instanceof Error ? error.message : 'Unknown error occurred';

        if (context && onStreamProgress && lastMessage) {
            const fixedParts = (lastMessage.parts || []).map(part => {
                const toolPart = part as { type?: string; state?: string };
                if (toolPart.type?.startsWith('tool-') && (toolPart.state === 'input-available' || toolPart.state === 'input-streaming')) {
                    return { ...part, state: 'output-error', errorText: errorMessage } as UIPart;
                }
                return part;
            });
            const fixedMessage: UIMessage = { ...lastMessage, parts: fixedParts };

            onStreamProgress('subagent_message_completed', {
                context,
                deltas: [],
                finalMessage: fixedMessage,
            });
        }

        updateTaskResult(task.id, {
            success: false,
            result: '',
            error: errorMessage,
            completedAt: new Date().toISOString(),
        });

        rearview.end(`agent:${task.id}`, '!');
        return {
            success: false,
            result: '',
            error: errorMessage,
        };
    } finally {
        try {
            await acpSessionManager.cleanupSessionForProvider(sessionThreadId, provider.id);
        } catch (error) {
            console.warn(`[Agent] Failed to clean up ACP session for ${provider.name}:`, error);
        }
    }
}

export type SubagentDidCompleteArgs = {
    success: boolean;
    message?: UIMessage;
    content: string;
    finishReason?: string;
    finishReasonNormalized?: string;
    providerResponseId?: string;
    usage?: { promptTokens: number; completionTokens: number; totalTokens: number; cachedInputTokens?: number };
};

/**
 * Sub-agent counterpart to `chat.message.didReceive`: lets trace/observability
 * plugins stitch the parent→sub-agent tree. All parent linkage lives on `task`;
 * the session marker mirrors the one executeAgent sets in toolHooksContext.
 */
export function fireSubagentDidCompleteHook(task: TaskRecord, threadId: string | undefined, args: SubagentDidCompleteArgs): void {
    try {
        const parsed = task.model ? parseModelString(task.model) : null;
        void pluginHooks
            .trigger('chat.subagent.didComplete', {
                taskId: task.id,
                threadId: task.parentThreadId ?? threadId ?? '',
                success: args.success,
                message: args.message,
                model: task.model || undefined,
                providerId: parsed?.providerId,
                parent: {
                    sessionId: `subagent:${task.id}`,
                    toolCallId: task.parentToolCallId,
                    threadId: task.parentThreadId,
                    messageId: task.parentMessageId,
                },
                response: {
                    content: args.content,
                    finishReason: args.finishReason,
                    finishReasonNormalized: args.finishReasonNormalized,
                    providerResponseId: args.providerResponseId,
                    usage: args.usage,
                },
            })
            .catch(err => console.error('[Plugins] Error in chat.subagent.didComplete hook:', err));
    } catch (err) {
        console.error('[Plugins] Failed to build chat.subagent.didComplete payload:', err);
    }
}

/**
 * Execute an agent task with streaming support
 */
export async function executeAgent(
    task: TaskRecord,
    model: LanguageModel,
    options?: SubagentExecutionOptions
): Promise<{
    success: boolean;
    result: string;
    error?: string;
}> {
    // Held while it runs, so `alma subagent send/stop` reach it (subagentControl.ts).
    const live = beginSubagentRun(task.id, options?.abortSignal);
    try {
        return await executeAgentRun(task, model, { ...options, abortSignal: live.signal });
    } finally {
        live.end();
    }
}

async function executeAgentRun(
    task: TaskRecord,
    model: LanguageModel,
    options: SubagentExecutionOptions
): Promise<{
    success: boolean;
    result: string;
    error?: string;
}> {
    const { onStreamProgress, onActivity, threadId, parentMessageId, parentToolCallId, abortSignal } = options || {};
    const noteActivity = () => {
        touchSubagentActivity(task.id);
        if (!getTask(task.id)?.runInBackground) onActivity?.();
    };
    const maxSteps = options?.maxSteps ?? resolveSubagentMaxSteps(task);
    // 倒后镜: every subagent execution is its own trail line.
    rearview.begin(`agent:${task.id}`, 'agent', threadId ?? task.parentThreadId ?? null);

    // An explicit Task/managed-agent model must win over the global coder backend
    // selection. Otherwise Developer-style managed agents can save a preferred
    // model in settings but still execute through Claude Code/ACP and ignore it.
    const runACP = async (provider: Provider, modelId: string) => {
        console.log(`[Agent] Using ACP provider for ${task.subagentType} task: ${task.id} -> ${provider.name} (${modelId})`);
        setSubagentRunMode(task.id, 'acp'); // its CLI takes no messages mid-run

        const savedContext = toolHooksContext.getContext();
        toolHooksContext.setContext({
            threadId: threadId ?? savedContext?.threadId ?? '',
            messageId: parentMessageId ?? savedContext?.messageId ?? '',
            sessionId: `subagent:${task.id}`,
            source: savedContext?.source,
            visionInput: await resolveSubagentVisionInput(`${provider.id}:${modelId}`, savedContext?.visionInput),
        });

        try {
            return await executeWithACPProvider(task, provider, modelId, options);
        } finally {
            if (savedContext) {
                toolHooksContext.setContext(savedContext);
            } else {
                toolHooksContext.clearContext();
            }
        }
    };

    // A preferred model on an ACP provider is that agent doing the whole
    // task, whatever the subagent type (Discord: tangcuyu).
    const explicitACP = resolveExplicitACPModel(task);
    if (explicitACP) {
        return runACP(explicitACP.provider, explicitACP.modelId);
    }

    if (task.subagentType === 'coder' && !task.model?.trim()) {
        const strategy = await resolveCoderExecutionStrategy(task);
        if (strategy.warning) {
            appendTaskMessage(task.id, 'system', `⚠️ ${strategy.warning}`);
        }

        if (strategy.kind === 'acp') {
            return runACP(strategy.provider, strategy.modelId);
        }

        if (strategy.kind === 'claude-code') {
            const acpxAvailable = !!getAcpxPath();
            console.log(`[Agent] Using Claude Code CLI for coder task: ${task.id} (acpx: ${acpxAvailable})`);
            try {
                // A subprocess crash (unexpected death, no result, not user-aborted) is
                // retried a bounded number of times instead of failing the task outright
                // (issue alma-releases#35 — "子 agent 挂了应自动重试").
                const MAX_CRASH_RETRIES = 2;
                let result = await executeWithClaudeCode(task, options);
                for (let attempt = 1; result.crashed && !options?.abortSignal?.aborted && attempt <= MAX_CRASH_RETRIES; attempt++) {
                    console.warn(`[Agent] Subagent process crashed (retry ${attempt}/${MAX_CRASH_RETRIES}): ${result.error?.substring(0, 200)}`);
                    appendTaskMessage(task.id, 'system', `⚠️ Subagent process crashed — automatic retry ${attempt}/${MAX_CRASH_RETRIES}`);
                    result = await executeWithClaudeCode(task, options);
                }
                return result;
            } catch (err) {
                console.warn(`[Agent] Claude Code CLI failed, falling back to built-in agent:`, err);
            }
        }
    }

    // Save parent tool hooks context and replace it with an isolated subagent context.
    // sessionId carries a stable marker so downstream tools (e.g. Bash approvals) can detect subagent execution.
    const savedContext = toolHooksContext.getContext();
    const context = threadId && parentMessageId && onStreamProgress ? createSubagentContext(task.id, threadId, parentMessageId, parentToolCallId) : null;
    toolHooksContext.setContext({
        threadId: threadId ?? savedContext?.threadId ?? '',
        messageId: context?.subagentMessageId ?? parentMessageId ?? savedContext?.messageId ?? '',
        sessionId: `subagent:${task.id}`,
        source: savedContext?.source,
    });

    // Declare these outside try so the catch block can access them for cleanup
    let lastMessage: UIMessage | null = null;

    // Sub-agent counterpart to `chat.message.didReceive`: lets trace/observability
    // plugins stitch the parent→sub-agent tree. All parent linkage lives on `task`;
    // the session marker mirrors the one set in toolHooksContext above.
    const fireSubagentDidComplete = (args: SubagentDidCompleteArgs): void => fireSubagentDidCompleteHook(task, threadId, args);

    // Declared OUTSIDE the try on purpose: the catch below reads all four to
    // describe the failure. `let` is block-scoped, so declaring them inside
    // the try made the catch throw `ReferenceError: streamError is not
    // defined` — which then escaped as an unhandledRejection and left tasks
    // stuck in 'running' forever, replacing a real error ("your input exceeds
    // the context window") with a bug in the code meant to report it.
    let lastToolCall: { name: string; state?: string; input?: string; output?: string } | undefined;
    let toolCallCount = 0;
    const seenToolCallIds = new Set<string>();
    /** The stream's own error, which is more specific than what terminateOnError rethrows. */
    let streamError: unknown;
    /**
     * The provider's own stream error, kept whether or not progress is on: a
     * run that then ends as an abort (the Go bridge's end, terminateOnError)
     * failed because of it, and "Generation stopped" would hide a 429 the
     * caller should back off from (Discord: SongRenShuo).
     */
    let providerError: Error | undefined;

    try {
        // Update task status to running
        updateTaskStatus(task.id, 'running');

        // Get tools and system prompt for this subagent type
        const tools = getToolsForSubagent(task.subagentType);
        let systemPrompt = getSystemPromptForSubagent(task.subagentType) + buildSubagentEnvironmentNote(task);

        const managedAgentPrompt = resolveAgentProfileSystemPrompt(task.agentProfileId, task.workspacePath);
        if (managedAgentPrompt) {
            systemPrompt += `\n\n<managed_agent_profile>\n${managedAgentPrompt}\n</managed_agent_profile>`;
            systemPrompt +=
                '\n\nWhen delegating to another managed specialist, call the Task tool with agent_id instead of only relying on a generic subagent_type.';
        }

        const managedAgentCatalogPrompt = getManagedAgentCatalogPrompt(task.agentProfileId);
        if (managedAgentCatalogPrompt) {
            systemPrompt += `\n\n<managed_agent_catalog>\n${managedAgentCatalogPrompt}\n</managed_agent_catalog>`;
        }

        // Node's skills cache as this prompt read it, for Go's own build of
        // the same prompt (go-bridge(subagent prompt)).
        // Without the skills that hand work off (subagentSplit).
        const skillsSplit = skillsManager.subagentSplit();

        // Inject available skills context for skill-capable subagents
        const toolKeys = SUBAGENT_TOOL_SETS[task.subagentType] || [];
        if (toolKeys.includes('Skill')) {
            if (skillsSplit.enabled.length > 0) {
                const skillsContext = skillsManager.buildSkillsContext(skillsSplit.enabled);
                if (skillsContext) {
                    systemPrompt += `\n\n<available_skills>\n${skillsContext}\n</available_skills>`;
                    systemPrompt += `\n\nWhen you need extended capabilities (web search, web fetch, etc.), use the Skill tool to invoke the appropriate skill from <available_skills>. Follow skill instructions exactly.`;
                }
            }
        }

        const preferredModel = await resolvePreferredBuiltinModel(task);
        const executionModel = preferredModel || model;
        // Identify the model as "providerId:modelId" so the Responses API
        // statefulness policy can be applied (see getStatelessResponsesProviderOptions).
        // Preferred models carry it on the task; the parent-model fallback
        // recovers it from the model registry when it is the same instance.
        const parentModelContext = getCurrentModelContext(threadId ?? task.parentThreadId ?? undefined);
        const executionModelString = preferredModel
            ? (task.model?.trim() ?? null)
            : parentModelContext && parentModelContext.model === model
              ? `${parentModelContext.providerId}:${parentModelContext.modelId}`
              : null;
        // The tool context was rebuilt for the sub-agent above. Carry the
        // capability of the model that ACTUALLY won selection into that new
        // context; omitting it made every provider fail closed after Task
        // delegation even when the parent/model catalog said vision=true.
        const subagentVisionInput = await resolveSubagentVisionInput(executionModelString, savedContext?.visionInput);
        toolHooksContext.setContext({
            threadId: threadId ?? savedContext?.threadId ?? '',
            messageId: context?.subagentMessageId ?? parentMessageId ?? savedContext?.messageId ?? '',
            sessionId: `subagent:${task.id}`,
            source: savedContext?.source,
            visionInput: subagentVisionInput,
        });
        const statelessResponsesOptions = await getStatelessResponsesProviderOptions(executionModelString);
        const statelessResponseProviderKeys = getStatelessResponseProviderKeys((statelessResponsesOptions ?? {}) as Record<string, unknown>);
        // The profile's reasoning effort applies to the profile's own model. It
        // used to be dropped here entirely, so a subagent pinned to a reasoning
        // model always ran at the provider default.
        // A Task call's own reasoning_effort applies to the inherited model too.
        const reasoningOptions =
            preferredModel || task.reasoningEffortFromCaller ? await getReasoningProviderOptions(executionModelString, task.reasoningEffort) : undefined;
        if (reasoningOptions) {
            appendTaskMessage(task.id, 'system', `Reasoning effort: ${task.reasoningEffort}`);
        }
        labelSubagentContext(
            context,
            executionModelString ?? (typeof executionModel === 'string' ? executionModel : executionModel.modelId),
            reasoningOptions ? task.reasoningEffort : undefined
        );
        const subagentProviderOptions = mergeProviderOptions(statelessResponsesOptions as Record<string, JSONObject> | undefined, reasoningOptions);
        // Fast mode: the agent's own pin, else the Settings → Agents pin, else the parent chat's choice.
        const subagentServiceTierHeader = await resolveSubagentServiceTierHeader(executionModelString, task.parentThreadId ?? threadId, task.agentProfileId);
        // The subagent's model calls name a session of the run's own, under
        // the chat that started it (subagentSessionId): its model comes with
        // usage:false, so the tracking middleware that adds x-session-id
        // never sees it and a session-grouping gateway (Magpie) listed each
        // run as an anonymous session; the parent's id instead pinned all of
        // a chat's concurrent subagents to one account.
        const subagentHeaders = withSessionHeader(subagentServiceTierHeader, subagentSessionId(task.parentThreadId ?? threadId ?? currentLlmSession(), task.id)) ?? {};

        /**
         * Mirror each tool call into the task's JSONL log as it reaches a
         * terminal state, and remember the last one.
         *
         * Only the ACP branch used to write this log, so a failing
         * general-purpose subagent left no log file at all — the very case
         * where one is needed. Truncated hard: this is a breadcrumb trail, not
         * a transcript.
         */
        const recordToolProgress = (uiMessage: UIMessage) => {
            for (const part of uiMessage.parts || []) {
                const p = part as { type?: string; state?: string; toolCallId?: string; input?: unknown; output?: unknown; errorText?: string };
                if (!p.type?.startsWith('tool-') || !p.toolCallId) continue;
                const settled = p.state === 'output-available' || p.state === 'output-error';
                if (!settled || seenToolCallIds.has(p.toolCallId)) continue;
                seenToolCallIds.add(p.toolCallId);
                const brief = (v: unknown, max: number) => {
                    if (v === undefined || v === null) return undefined;
                    const s = typeof v === 'string' ? v : JSON.stringify(v);
                    return s.length > max ? `${s.slice(0, max)}…` : s;
                };
                noteToolCall({
                    name: p.type.slice('tool-'.length),
                    state: p.state,
                    input: brief(p.input, 400),
                    output: brief(p.state === 'output-error' ? p.errorText : p.output, 400),
                });
            }
        };
        /** One settled tool call, already shortened (a Go run sends these ready-made). */
        function noteToolCall(call: { name: string; state?: string; input?: string; output?: string }) {
            toolCallCount++;
            lastToolCall = call;
            appendTaskMessage(
                task.id,
                'tool',
                `${call.state === 'output-error' ? '❌' : '✅'} #${toolCallCount} ${call.name} ${call.input ?? ''}${call.output ? `\n→ ${call.output}` : ''}`
            );
        }

        // First-class trace for the subagent turn — same non-droppable contract as
        // the top-level chat path: born 'running'/'unrecorded', truth written per step.
        const traceMsgId = `sub_${task.id}`;
        const traceThreadId = threadId ?? task.parentThreadId ?? '';
        const execModelId = typeof executionModel === 'string' ? executionModel : executionModel.modelId;
        const execProvider = typeof executionModel === 'string' ? null : executionModel.provider;
        agentTracingService.start({
            messageId: traceMsgId,
            threadId: traceThreadId,
            surface: 'subagent',
            model: execModelId ?? null,
            providerId: execProvider,
        });

        // Subagents run one long tool loop with no turn boundary, so without
        // this a delegation that reads a dozen files overflows the model's
        // window and the provider rejects every later step. Same trigger
        // arithmetic and compactor as the parent chat loop; the compacted
        // list stays live-only (the SDK carries it into the following steps).
        const compactionStep = await (async () => {
            try {
                const settingsResult = databaseService.getSettings();
                const autoCompactSettings = resolveAutoCompactSettings(settingsResult ? JSON.parse(settingsResult.settingsData) : null);
                if (!autoCompactSettings.enabled) return null;
                const capabilities = await resolveModelCapabilitiesFromString(executionModelString ?? execModelId ?? '');
                const contextWindow = effectiveContextWindow(
                    contextLimitKey(executionModelString ? parseModelString(executionModelString)?.providerId : undefined, execModelId ?? ''),
                    capabilities.contextWindow
                );
                const summaryParsed = autoCompactSettings.summaryModel ? parseModelString(autoCompactSettings.summaryModel) : null;
                const summaryModel = (summaryParsed && (await getAIModelByProviderId(summaryParsed.providerId, summaryParsed.modelId))) || executionModel;
                return createSubagentCompactionStep({
                    label: task.id,
                    contextWindow,
                    outputLimit: capabilities.maxOutputTokens,
                    thresholdPercent: autoCompactSettings.threshold,
                    keepRecentMessages: autoCompactSettings.keepRecentMessages,
                    systemPrompt,
                    toolDefinitionTokens: estimateTokensFromText(JSON.stringify(tools)),
                    summaryModel,
                });
            } catch (error) {
                console.warn(`[Agent:AutoCompact ${task.id}] Disabled for this run: ${error instanceof Error ? error.message : String(error)}`);
                return null;
            }
        })();

        // go-bridge(subagent): the model loop runs in Go when Go builds this
        // model the same way (go-subagent-bridge.ts); the tools, compaction,
        // traces and progress events stay here.
        const goEnd = await (async (): Promise<GoSubagentEnd | null> => {
            if (!goSubagentsEnabled() || !executionModelString) return null;
            const parsedExec = parseModelString(executionModelString);
            if (!parsedExec) return null;
            const resolved = resolveGoSubagentProvider(parsedExec.providerId);
            if ('blocker' in resolved) {
                console.info(`[Subagent ${task.id}] runs in Node: ${resolved.blocker}`);
                return null;
            }
            const preferredBlocker = goSubagentPreferredBlocker(resolved.providerType, preferredModel !== null);
            if (preferredBlocker) {
                console.info(`[Subagent ${task.id}] runs in Node: ${preferredBlocker}`);
                return null;
            }
            if ((await resolveModelCapabilities(parsedExec.providerId, parsedExec.modelId)).functionCalling !== true) return null;
            if (Object.values(tools).some(t => (t as { type?: string } | undefined)?.type === 'provider')) return null;
            const progress = context && onStreamProgress ? { context, onStreamProgress } : null;
            // Go runs the file and web tools itself where the main turn would (go-subagent-bridge.ts).
            const hooksCtx = toolHooksContext.getContext();
            const native = goSubagentNativeTools({ threadId: hooksCtx?.threadId ?? '', source: hooksCtx?.source });
            console.info(`[Subagent ${task.id}] runs in Go`);
            setSubagentRunMode(task.id, 'go');
            const run = await runSubagentInGo(
                {
                    runId: task.id,
                    threadId: traceThreadId,
                    providerId: parsedExec.providerId,
                    modelId: parsedExec.modelId,
                    provider: resolved.provider,
                    ...(await goSubagentModelFlags(resolved.providerType, parsedExec.modelId, preferredModel !== null)),
                    ...goSubagentSession(preferredModel !== null, parentModelContext?.threadId),
                    systemPrompt,
                    // go-bridge(subagent prompt): Go builds systemPrompt from these
                    // itself; Node's string is the fallback (ALMA_NODE_SUBAGENT_PROMPT=1: Node's).
                    ...(process.env.ALMA_NODE_SUBAGENT_PROMPT === '1'
                        ? {}
                        : {
                              systemPromptInput: {
                                  subagentType: task.subagentType,
                                  agentProfileId: task.agentProfileId,
                                  workspacePath: task.workspacePath,
                                  skills: skillsSplit,
                              },
                          }),
                    prompt: task.prompt,
                    tools: await toolSchemas(tools, undefined, native ? { safetyMode: native.safetyMode, allowed: native.allowed } : undefined),
                    ...(native
                        ? {
                              nativeTools: native.config,
                              overflowDir: native.overflowDir,
                              bashContext: { threadId: hooksCtx?.threadId ?? '', messageId: hooksCtx?.messageId ?? '' },
                          }
                        : {}),
                    ...(subagentProviderOptions ? { providerOptions: subagentProviderOptions } : {}),
                    ...(Object.keys(subagentHeaders).length ? { headers: subagentHeaders } : {}),
                    visionInput: subagentVisionInput,
                    maxSteps,
                    compaction: !!compactionStep,
                    progress: !!progress,
                    ...(progress ? { deltaThreadId: progress.context.threadId, deltaMessageId: progress.context.subagentMessageId } : {}),
                },
                {
                    tools,
                    visitRearview: visitRearviewForTools,
                    cleanToolResult,
                    bashGate: bashApprovalGate,
                    bashStream: (toolCallId, chunk) => {
                        noteActivity();
                        getBashStreamingInfo()?.onStream(toolCallId, -1, chunk);
                    },
                    ...(compactionStep ? { compact: args => compactionStep(args as Parameters<typeof compactionStep>[0]) } : {}),
                    onAdded: message => {
                        noteActivity();
                        lastMessage = message as UIMessage;
                        progress?.onStreamProgress('subagent_message_added', { context: progress.context, message: lastMessage });
                    },
                    onDelta: deltas => {
                        noteActivity();
                        progress?.onStreamProgress('subagent_message_delta', { context: progress.context, deltas });
                    },
                    onTool: ev => {
                        noteActivity();
                        noteToolCall(ev);
                    },
                    onStep: step => {
                        noteActivity();
                        agentTracingService.recordStep(traceMsgId, step);
                    },
                    onStreamError: error => {
                        console.error('[Subagent] Stream error:', error);
                        agentTracingService.recordError(traceMsgId, error);
                        // The streamText loop below takes streamError only from
                        // readUIMessageStream's onError, which runs with progress
                        // and sees the error chunk's text as a plain Error (not
                        // the provider's AI_APICallError); without progress the
                        // thrown error is the cause.
                        if (!providerError) providerError = streamErrorOf(error);
                        if (progress && !streamError) streamError = new Error(providerError.message);
                    },
                },
                abortSignal
            );
            if ('fallback' in run) {
                console.info(`[Subagent ${task.id}] runs in Node: ${run.fallback}`);
                setSubagentRunMode(task.id, 'node');
                return null;
            }
            const end = run.end;
            if (end.finalMessage) lastMessage = end.finalMessage as UIMessage;
            if (end.error || end.aborted) {
                const failed = goSubagentError(end.error ?? { name: 'AbortError', message: 'This operation was aborted' });
                if (!streamError) streamError = failed;
                throw failed;
            }
            agentTracingService.finalize(traceMsgId, { status: 'completed' });
            progress?.onStreamProgress('subagent_message_completed', { context: progress.context, deltas: [], finalMessage: lastMessage ?? undefined });
            return end;
        })();

        let finalResult: Pick<Awaited<ReturnType<typeof streamText>>, 'text' | 'steps' | 'totalUsage'>;
        if (goEnd) {
            finalResult = goSubagentFinalResult(goEnd) as unknown as typeof finalResult;
        } else {
            // Execute the agent using streamText with reactive context-overflow recovery
            // (mirrors server-go runSubagent, Discord: SongRenShuo).
            const MAX_REACTIVE_COMPACTIONS = 2;
            const deltaTracker = new SubagentDeltaTracker();
            let firstMessage = true;
            let committedParts: UIPart[] = [];
            let curMessages: ModelMessage[] = [{ role: 'user', content: task.prompt }];
            let completedSteps = 0;
            const limitKey = contextLimitKey(executionModelString ? parseModelString(executionModelString)?.providerId : undefined, execModelId ?? '');
            let lastOverrideWindow: number | undefined;

            let resolvedResult: Pick<Awaited<ReturnType<typeof streamText>>, 'text' | 'steps' | 'totalUsage'> | null = null;
            for (let reactiveAttempt = 0; ; ) {
                const remainingSteps = Math.max(1, maxSteps - completedSteps);
                let lastPreparedMessages: ModelMessage[] = curMessages;
                let lastPreparedStep = completedSteps;
                let lastPreparedSteps: StepResult<ToolSet>[] = [];
                let attemptStreamError: unknown = null;
                let attemptProviderError: Error | undefined;
                let attemptCompletedSteps = 0;

                const result = streamText({
                    model: executionModel,
                    ...(subagentProviderOptions ? { providerOptions: subagentProviderOptions } : {}),
                    headers: subagentHeaders,
                    instructions: systemPrompt,
                    messages: curMessages,
                    tools,
                    // Self-heal malformed tool calls (wrong param names, stringified
                    // numbers) instead of bouncing the validation error back to the model.
                    repairToolCall,
                    stopWhen: stepCountIs(remainingSteps),
                    prepareStep: async (rawStepArgs: { steps: StepResult<ToolSet>[]; stepNumber: number; messages: ModelMessage[] }) => {
                        const globalStep = completedSteps + rawStepArgs.stepNumber;
                        // What `alma subagent send` sent, in place before this step.
                        const steeredMessages = applySubagentSteers(task.id, rawStepArgs.messages);
                        const steered = steeredMessages !== rawStepArgs.messages;
                        const stepArgs = { ...rawStepArgs, stepNumber: globalStep, messages: steered ? steeredMessages : rawStepArgs.messages };
                        const compacted = compactionStep ? await compactionStep(stepArgs) : undefined;
                        const baseMessages = compacted ?? stepArgs.messages;
                        // MCP / ChromeRelay tool images bypass the per-tool vision gates.
                        const messages = stripImagesForNonVisionModel(baseMessages, subagentVisionInput);
                        const stepMessages =
                            statelessResponseProviderKeys.length > 0 ? stripUnpersistedResponseItemIds(messages, statelessResponseProviderKeys) : messages;
                        lastPreparedMessages = stepMessages;
                        lastPreparedStep = globalStep;
                        lastPreparedSteps = stepArgs.steps;
                        const reportStep = budgetStep(globalStep, maxSteps, stepMessages);
                        if (reportStep) {
                            if (reportStep.messages) lastPreparedMessages = reportStep.messages;
                            return reportStep;
                        }
                        return statelessResponseProviderKeys.length > 0 || compacted || steered || messages !== baseMessages ? { messages: stepMessages } : {};
                    },
                    abortSignal,
                    onStepEnd: stepResult => {
                        attemptCompletedSteps++;
                        agentTracingService.recordStep(traceMsgId, stepResult);
                    },
                    onError: ({ error }) => {
                        if (!attemptStreamError) attemptStreamError = error;
                        if (!attemptProviderError) attemptProviderError = streamErrorOf(error);
                    },
                    onAbort: () => agentTracingService.finalize(traceMsgId, { status: 'aborted', fallbackSource: 'abort' }),
                });

                try {
                    if (context && onStreamProgress) {
                        const messageStream = readUIMessageStream({
                            stream: toUIMessageStream({
                                stream: result.stream,
                                tools,
                                // Without this the SDK's default masks every stream/tool
                                // failure as the literal "An error occurred." — and since
                                // terminateOnError rethrows that text, it is what ends up
                                // recorded as the task's error, leaving nothing to
                                // diagnose. Alma runs locally; the user IS the client the
                                // mask exists to protect.
                                onError: error => (error instanceof Error ? error.message : typeof error === 'string' ? error : JSON.stringify(error)),
                            }),
                            terminateOnError: true,
                            onError: error => {
                                console.error('[Subagent] Stream error:', error);
                                if (!attemptStreamError) attemptStreamError = error;
                                if (!attemptProviderError) attemptProviderError = streamErrorOf(error);
                            },
                        });

                        // Coalesced for the same reason as the main chat loop: the SDK's
                        // per-chunk whole-message clones accumulate unbounded when the
                        // consumer lags, and subagents run several at a time.
                        for await (const uiMessage of coalesceLatest(messageStream)) {
                            noteActivity();
                            const mergedMessage =
                                committedParts.length > 0
                                    ? { ...uiMessage, parts: [...committedParts, ...((uiMessage.parts ?? []) as UIPart[])] as UIMessage['parts'] }
                                    : uiMessage;
                            lastMessage = mergedMessage;
                            recordToolProgress(mergedMessage);

                            if (firstMessage) {
                                onStreamProgress('subagent_message_added', {
                                    context,
                                    message: mergedMessage,
                                });
                                deltaTracker.initializeWithParts(mergedMessage.parts || []);
                                firstMessage = false;
                                continue;
                            }

                            const deltas = deltaTracker.computeDeltas(context.threadId, context.subagentMessageId, mergedMessage.parts || []);

                            if (deltas.length > 0) {
                                onStreamProgress('subagent_message_delta', {
                                    context,
                                    deltas,
                                });
                            }
                        }
                    }

                    // Wait for the final result
                    resolvedResult = await result;
                    // The SDK can close an aborted stream normally and return
                    // the last completed tool step. It is not a final answer.
                    abortSignal?.throwIfAborted();
                    agentTracingService.finalize(traceMsgId, { status: 'completed' });
                    if (context && onStreamProgress) {
                        onStreamProgress('subagent_message_completed', {
                            context,
                            deltas: [],
                            finalMessage: lastMessage ?? undefined,
                        });
                    }
                    break;
                } catch (attemptErr) {
                    completedSteps += attemptCompletedSteps;
                    const cause = providerErrorWins(attemptStreamError ?? attemptErr, attemptProviderError, abortSignal);
                    if (!abortSignal?.aborted && isTokenLimitError(cause)) {
                        const errText =
                            cause instanceof Error
                                ? `${cause.message}\n${typeof (cause as { responseBody?: unknown }).responseBody === 'string' ? (cause as { responseBody?: string }).responseBody : ''}`
                                : String(cause);
                        const parsed = parseRejectedTokens(errText);
                        const rejected =
                            parsed ??
                            (lastPreparedMessages.length > 0
                                ? estimateModelMessagesTokens(lastPreparedMessages, true) + estimateTokensFromText(systemPrompt) + estimateTokensFromText(JSON.stringify(tools)) + 50
                                : 0);
                        if (rejected > 1000 && limitKey) recordRejection(limitKey, rejected);
                        const baseClamp = rejected > 1000 ? Math.max(8_000, Math.floor(rejected * 0.85)) : lastOverrideWindow;
                        const nextWindow =
                            baseClamp !== undefined
                                ? reactiveAttempt > 0
                                    ? Math.max(8_000, Math.floor(Math.min(lastOverrideWindow ?? baseClamp, baseClamp) * 0.6))
                                    : Math.min(lastOverrideWindow ?? baseClamp, baseClamp)
                                : undefined;
                        lastOverrideWindow = nextWindow;
                        if (compactionStep && reactiveAttempt < MAX_REACTIVE_COMPACTIONS && lastPreparedMessages.length >= 2) {
                            const compactedMsgs = await compactionStep({
                                steps: lastPreparedSteps,
                                stepNumber: lastPreparedStep,
                                messages: lastPreparedMessages,
                                force: true,
                                ...(nextWindow !== undefined ? { contextWindowOverride: nextWindow } : {}),
                            });
                            if (compactedMsgs && compactedMsgs.length > 0) {
                                reactiveAttempt++;
                                curMessages = compactedMsgs;
                                if (lastMessage?.parts?.length) committedParts = [...(lastMessage.parts as UIPart[])];
                                console.log(
                                    `[Agent:AutoCompact ${task.id}] Reactive compaction #${reactiveAttempt} succeeded (${lastPreparedMessages.length} -> ${compactedMsgs.length} messages); resuming subagent`
                                );
                                continue;
                            }
                        }
                    }
                    agentTracingService.recordError(traceMsgId, attemptStreamError ?? attemptErr);
                    if (!streamError) streamError = attemptStreamError ?? attemptErr;
                    if (!providerError && attemptProviderError) providerError = attemptProviderError;
                    throw attemptErr;
                }
            }
            finalResult = resolvedResult!;
        }
        const producedText = await finalResult.text;
        abortSignal?.throwIfAborted();
        let finalText = producedText;
        if (!finalText) {
            // Never answer an empty run with a content-free "completed": report
            // what it actually did so the caller can act. See
            // describeEmptySubagentResult.
            let toolNames: string[] = [];
            let stepCount = 0;
            let reason: string | undefined;
            try {
                const emptySteps = await finalResult.steps;
                stepCount = emptySteps.length;
                toolNames = emptySteps.flatMap(st => (st.toolCalls ?? []).map(tc => tc.toolName));
                reason = emptySteps[emptySteps.length - 1]?.finishReason ?? undefined;
            } catch {
                // best effort — the description still says what it can
            }
            finalText = describeEmptySubagentResult({ toolNames, finishReason: reason, steps: stepCount });
            console.warn(`[Subagent] produced no final text; returning an explanatory result instead (${toolNames.length} tool calls, reason=${reason})`);
        }

        // Gather finish reason / response id / usage from the final step for the
        // trace hook (best-effort — mirrors the top-level path in server.ts).
        let subFinishReason: string | undefined;
        let subFinishReasonNormalized: string | undefined;
        let subProviderResponseId: string | undefined;
        let subUsage: { promptTokens: number; completionTokens: number; totalTokens: number; cachedInputTokens?: number } | undefined;
        try {
            const steps = await finalResult.steps;
            const last = steps && steps.length > 0 ? steps[steps.length - 1] : undefined;
            if (last) {
                subFinishReason = last.rawFinishReason ?? undefined;
                subFinishReasonNormalized = last.finishReason ?? undefined;
                subProviderResponseId = last.response?.id ?? undefined;
                if (last.usage) {
                    subUsage = {
                        promptTokens: last.usage.inputTokens ?? 0,
                        completionTokens: last.usage.outputTokens ?? 0,
                        totalTokens: last.usage.totalTokens ?? 0,
                        cachedInputTokens: last.usage.inputTokenDetails.cacheReadTokens,
                    };
                }
            }
        } catch (err) {
            console.warn('[Subagent] Failed to capture final step metadata for hook:', err);
        }

        // One usage row for the whole run, under the model that actually ran it.
        // Subagents on a different model than the parent (Grok planner under a
        // Claude chat) were invisible on the usage page before this.
        try {
            const total = await finalResult.totalUsage;
            // An ACP agent's counts measure its last request; its record takes the whole run.
            const spent = acpSpentUsage(await finalResult.steps);
            recordAuxUsage(
                {
                    purpose: 'subagent',
                    modelString: executionModelString ?? 'unknown',
                    threadId: task.parentThreadId ?? threadId ?? null,
                },
                spent ??
                    (total && (total.inputTokens || total.outputTokens)
                        ? {
                              inputTokens: total.inputTokens ?? 0,
                              outputTokens: total.outputTokens ?? 0,
                              cachedInputTokens: total.inputTokenDetails?.cacheReadTokens ?? 0,
                              cacheWriteInputTokens: total.inputTokenDetails?.cacheWriteTokens ?? 0,
                              reasoningTokens: total.outputTokenDetails?.reasoningTokens ?? 0,
                              totalTokens: (total.inputTokens ?? 0) + (total.outputTokens ?? 0),
                          }
                        : null)
            );
        } catch (err) {
            console.warn('[Subagent] Failed to record run usage:', err);
        }

        // Backstop finalize (idempotent — onFinish usually wins). Supplies the
        // post-gen finish reason as a fallback only if no step ever recorded one.
        agentTracingService.finalize(traceMsgId, {
            status: 'completed',
            ...(subFinishReason ? { fallbackReason: subFinishReason, fallbackReasonNormalized: subFinishReasonNormalized, fallbackSource: 'finish' } : {}),
        });

        fireSubagentDidComplete({
            success: true,
            message: lastMessage ?? undefined,
            content: finalText,
            finishReason: subFinishReason,
            finishReasonNormalized: subFinishReasonNormalized,
            providerResponseId: subProviderResponseId,
            usage: subUsage,
        });

        // Update task with result
        updateTaskResult(task.id, {
            success: true,
            result: finalText,
            completedAt: new Date().toISOString(),
        });

        rearview.end(`agent:${task.id}`, '\u2713');
        return {
            success: true,
            result: finalText,
        };
    } catch (error) {
        // Prefer the stream's own error: what terminateOnError rethrows is the
        // rendered error text, while this is the object that actually failed,
        // with its name and stack intact.
        const cause = providerErrorWins(streamError ?? error, providerError, abortSignal);
        const described = describeFailure(cause, { lastToolCall, toolCallCount });
        const isAbortError = described.isAbort;
        const errorMessage = described.message;
        const failure = described.failure;
        // The log file is the thing someone reaches for after the fact, so the
        // failure has to reach it too — not just the in-memory record.
        // Deterministic abort attribution: whether the inbound signal had fired
        // at catch time separates "someone cancelled this task" (parent abort,
        // tool timeout) from "the transport died on its own" (undici
        // 'terminated' with a network cause) — the two look identical in the
        // bare error message.
        const signalState = abortSignal
            ? `aborted=${abortSignal.aborted}${abortSignal.aborted && abortSignal.reason ? ` reason=${String(abortSignal.reason).slice(0, 200)}` : ''}`
            : 'none';
        appendTaskMessage(
            task.id,
            'system',
            `❌ ${failure.name}: ${errorMessage}` +
                `\nabort signal: ${signalState}` +
                (lastToolCall ? `\nlast tool call: #${toolCallCount} ${lastToolCall.name} (${lastToolCall.state}) ${lastToolCall.input ?? ''}` : '') +
                (failure.stack ? `\n${failure.stack}` : '')
        );

        // Finalize the subagent trace (idempotent). The stream threw before a finish
        // reason was produced, so abort/error is the honest terminal state.
        agentTracingService.finalize(`sub_${task.id}`, {
            status: isAbortError ? 'aborted' : 'error',
            fallbackSource: isAbortError ? 'abort' : 'error',
            ...(isAbortError ? {} : { errorName: error instanceof Error ? error.name : 'Error', errorMessage }),
        });

        // Mark stuck tool parts as errored in the last known message so the UI/database
        // doesn't leave them in 'input-available' (Running) state forever.
        if (context && onStreamProgress && lastMessage) {
            const fixedParts = (lastMessage.parts || []).map(part => {
                const p = part as { type?: string; state?: string };
                if (p.type?.startsWith('tool-') && (p.state === 'input-available' || p.state === 'input-streaming')) {
                    return { ...part, state: 'output-error', errorText: errorMessage } as UIPart;
                }
                return part;
            });
            const fixedMessage: UIMessage = { ...lastMessage, parts: fixedParts };

            // Send completion event so the frontend marks the subagent as finished
            onStreamProgress('subagent_message_completed', {
                context,
                deltas: [],
                finalMessage: fixedMessage,
            });
        }

        // Notify trace plugins that the sub-agent turn ended (failed/aborted).
        // No finish reason / response id here — the stream threw before producing one.
        fireSubagentDidComplete({
            success: false,
            message: lastMessage ?? undefined,
            content: errorMessage,
        });

        // Update task with error/stopped status
        updateTaskResult(task.id, {
            success: false,
            result: '',
            error: errorMessage,
            completedAt: new Date().toISOString(),
            failure,
        });

        rearview.end(`agent:${task.id}`, '!');
        return {
            success: false,
            result: '',
            error: errorMessage,
        };
    } finally {
        // Restore the saved tool hooks context
        if (savedContext) {
            toolHooksContext.setContext(savedContext);
        } else {
            toolHooksContext.clearContext();
        }
    }
}

// Map to store running agent promises for background tasks
const runningAgents = new Map<string, Promise<{ success: boolean; result: string; error?: string }>>();

/**
 * Execute an agent in the background
 */
export function executeAgentInBackground(task: TaskRecord, model: LanguageModel, options?: SubagentExecutionOptions): void {
    const promise = executeAgent(task, model, options);
    runningAgents.set(task.id, promise);
    noteTaskAgentRunning(task.id, true);

    // Clean up after completion
    promise.finally(() => {
        runningAgents.delete(task.id);
        noteTaskAgentRunning(task.id, false);
    });
}

/**
 * A steer moves a foreground run to the background (foregroundTaskPromotion):
 * its record says runInBackground, so its completion resumes the thread, and
 * the run is tracked as executeAgentInBackground tracks its own, so TaskOutput
 * and TaskStop find it. false once it has finished.
 */
export function promoteForegroundRun(taskId: string, run: Promise<{ success: boolean; result: string; error?: string }>): boolean {
    const status = getTask(taskId)?.status;
    if (!status || status === 'completed' || status === 'failed') return false;
    markTaskRunInBackground(taskId);
    if (runningAgents.has(taskId)) return true;
    runningAgents.set(taskId, run);
    noteTaskAgentRunning(taskId, true);
    run.finally(() => {
        if (runningAgents.get(taskId) === run) runningAgents.delete(taskId);
        noteTaskAgentRunning(taskId, false);
    });
    return true;
}

/**
 * A background run the Go server drives (go-task-run.ts), tracked as
 * executeAgentInBackground tracks its own: `done` settles it.
 */
export function trackGoAgentRun(taskId: string): (result: { success: boolean; result: string; error?: string }) => void {
    let settle!: (result: { success: boolean; result: string; error?: string }) => void;
    const promise = new Promise<{ success: boolean; result: string; error?: string }>(resolve => (settle = resolve));
    runningAgents.set(taskId, promise);
    noteTaskAgentRunning(taskId, true);
    promise.finally(() => {
        if (runningAgents.get(taskId) === promise) runningAgents.delete(taskId);
        noteTaskAgentRunning(taskId, false);
    });
    return settle;
}

/**
 * Track an already-started agent execution promise in `runningAgents` and
 * `noteTaskAgentRunning` so `isAgentRunning`, `waitForAgent`, `/api/subagents`,
 * and Go's idle parker (`taskMirror.NodeRuns`) all observe it while it runs.
 */
export function trackRunningAgent(taskId: string, promise: Promise<{ success: boolean; result: string; error?: string }>): void {
    runningAgents.set(taskId, promise);
    noteTaskAgentRunning(taskId, true);
    promise.finally(() => {
        if (runningAgents.get(taskId) === promise) runningAgents.delete(taskId);
        noteTaskAgentRunning(taskId, false);
    });
}

/**
 * Wait for a background agent to complete
 */
export async function waitForAgent(taskId: string, timeout: number = 30000): Promise<{ success: boolean; result: string; error?: string } | null> {
    const promise = runningAgents.get(taskId);
    if (!promise) {
        return null;
    }

    // Race between the agent promise and a timeout
    const timeoutPromise = new Promise<null>(resolve => {
        setTimeout(() => resolve(null), timeout);
    });

    return Promise.race([promise, timeoutPromise]);
}

/**
 * Check if an agent is still running
 */
export function isAgentRunning(taskId: string): boolean {
    return runningAgents.has(taskId);
}

/**
 * Execute an agent using the current model from the registry
 */
export async function executeAgentWithCurrentModel(
    task: TaskRecord,
    options?: SubagentExecutionOptions
): Promise<{
    success: boolean;
    result: string;
    error?: string;
}> {
    const model = await resolveCurrentModel(options?.threadId);
    if (!model) {
        const error = 'No model available. Agent execution requires an active model context.';
        updateTaskResult(task.id, {
            success: false,
            result: '',
            error,
            completedAt: new Date().toISOString(),
        });
        return { success: false, result: '', error };
    }

    return executeAgent(task, model, options);
}

/**
 * Execute an agent in the background using the current model
 */
export async function executeAgentInBackgroundWithCurrentModel(task: TaskRecord, options?: SubagentExecutionOptions): Promise<boolean> {
    const model = await resolveCurrentModel(options?.threadId);
    if (!model) {
        updateTaskResult(task.id, {
            success: false,
            result: '',
            error: 'No model available. Agent execution requires an active model context.',
            completedAt: new Date().toISOString(),
        });
        return false;
    }

    executeAgentInBackground(task, model, options);
    return true;
}

/**
 * Fast as a header for a plugin model that offers the priority tier: the
 * agent profile's own pin, then the Settings → Agents pin, otherwise the
 * parent chat's choice. Read at run time so a resumed task follows the
 * current setting.
 */
export async function resolveSubagentServiceTierHeader(
    modelString: string | null,
    parentThreadId: string | null | undefined,
    agentProfileId: string | undefined
): Promise<Record<string, string>> {
    const parsed = modelString ? parseModelString(modelString) : null;
    if (!parsed || !providerRegistry.isPluginProvider(parsed.providerId)) return {};
    const settings = getManagedAgentsSettings();
    const profilePin = agentProfileId ? settings.profiles.find(profile => profile.id === agentProfileId)?.fastMode : undefined;
    const pinned = profilePin ?? settings.subagentFastMode;
    const fastMode = pinned === 'on' ? true : pinned === 'off' ? false : parentThreadId ? databaseService.getThreadById(parentThreadId)?.fastMode : null;
    try {
        const models = await providerRegistry.getModels(parsed.providerId);
        const tiers = models.find(m => m.id === parsed.modelId)?.capabilities?.serviceTiers;
        return serviceTierHeader(tiers, fastMode);
    } catch (error) {
        // No model list: run at the provider's default tier rather than fail the subagent.
        console.warn('[Subagent] Could not resolve service tiers:', error);
        return {};
    }
}
