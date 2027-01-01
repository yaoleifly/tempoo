/**
 * Mission Harness Orchestrator
 *
 * Implements the GAN-inspired Planner → Generator → Evaluator architecture
 * described in Anthropic's "Harness Design for Long-Running Application
 * Development" article.
 *
 * The harness manages a plan→build→evaluate loop with sprint contracts,
 * structured evaluation, and iteration.
 */

import type { HarnessPhase, HarnessProgressEvent, MissionSprintRecord, SprintCriterion, SprintGrade } from '../../shared/lib/agentCrew';
import { databaseService } from '../database-sqlite';
import { createTask, type TaskRecord, type TaskResult, type SubagentType } from './taskManager';
import { executeAgentWithCurrentModel } from './agentExecutor';
import { syncTaskStatusToCrew, syncTaskResultToCrew } from './agentCrewService';
import { buildPlannerPrompt, buildGeneratorPrompt, buildEvaluatorPrompt, buildMissionSummary } from './harnessPrompts';
import { settleEvaluation } from './harnessGrading';
import {
    getMissionArtifactDir,
    writeSpecArtifact,
    writeContractArtifact,
    writeGeneratorArtifact,
    writeEvaluationArtifact,
    writeSummaryArtifact,
} from './harnessArtifacts';
import type { SubagentStreamCallback } from './subagentStreaming';
import { resolveManagedAgentProfile, getManagedAgentCatalogPrompt } from './managedAgents';
import * as fs from 'fs';
import { jsonrepair } from 'jsonrepair';

const DEFAULT_MAX_ITERATIONS = 5;

export interface MissionHarnessConfig {
    missionId: string;
    threadId: string;
    rootMessageId: string;
    userBrief: string;
    maxIterationsPerSprint?: number;
    onProgress?: (event: HarnessProgressEvent) => void;
    /** Streaming callback — forwarded to all internal agent executions so the UI shows live output */
    onStreamProgress?: SubagentStreamCallback;
    /** Parent tool call ID for subagent message linking */
    parentToolCallId?: string;
}

// Track running harnesses for cancellation
const activeHarnesses = new Map<string, AbortController>();

function emitProgress(config: MissionHarnessConfig, phase: HarnessPhase, detail: string, extra?: Partial<HarnessProgressEvent>): void {
    config.onProgress?.({ phase, detail, ...extra });
}

function updateMissionPhase(missionId: string, phase: HarnessPhase, sprintId?: string): void {
    try {
        databaseService.updateAgentMission(missionId, {
            currentPhase: phase,
            currentSprintId: sprintId || null,
        });
    } catch (err) {
        console.warn('[Harness] Failed to update mission phase:', err);
    }
}

/**
 * Execute a task and wait for its completion.
 *
 * Uses the existing createTask + executeAgentWithCurrentModel flow,
 * and returns the result when the task completes.
 */
async function executeHarnessAgent(
    config: MissionHarnessConfig,
    params: {
        description: string;
        prompt: string;
        subagentType: SubagentType;
        agentProfileId?: string;
        harnessRole: 'planner' | 'generator' | 'evaluator';
        sprintId?: string;
        attemptNumber?: number;
    },
    abortSignal?: AbortSignal
): Promise<{ task: TaskRecord; result: TaskResult }> {
    // Resolve managed agent profile if specified
    const managedAgent = params.agentProfileId ? resolveManagedAgentProfile(params.agentProfileId) : null;
    const effectiveSubagentType = (managedAgent?.executionMode || params.subagentType) as SubagentType;

    const task = createTask(params.description, params.prompt, effectiveSubagentType, managedAgent?.model, undefined, false, {
        agentProfileId: managedAgent?.id,
        agentProfileName: managedAgent?.name,
        agentExecutionMode: managedAgent?.executionMode as SubagentType | undefined,
        parentThreadId: config.threadId,
        parentMessageId: config.rootMessageId,
        missionId: config.missionId,
        reasoningEffort: managedAgent?.reasoningEffort,
    });

    // Register the run with harness metadata
    try {
        const run = databaseService.getAgentRunByTaskId(task.id);
        if (run) {
            databaseService.updateAgentRun(run.id, {
                harnessRole: params.harnessRole,
                sprintId: params.sprintId || null,
                attemptNumber: params.attemptNumber || null,
            });
        }
    } catch (err) {
        console.warn('[Harness] Failed to update run harness metadata:', err);
    }

    const result = await executeAgentWithCurrentModel(task, {
        threadId: config.threadId,
        parentMessageId: config.rootMessageId,
        parentToolCallId: config.parentToolCallId,
        abortSignal,
        onStreamProgress: config.onStreamProgress,
    });

    syncTaskStatusToCrew(task.id, result.success ? 'completed' : 'failed');
    syncTaskResultToCrew(task.id, result);

    return {
        task,
        result: {
            success: result.success,
            result: result.result || '',
            error: result.error,
            completedAt: new Date().toISOString(),
        },
    };
}

/**
 * Read a JSON artifact file written by an agent. LLM-written JSON is frequently
 * not strictly valid — unescaped quotes inside string values (very common with
 * CJK text like `"…"今天"按钮…"`), trailing commas, or ```json fences. Strict
 * JSON.parse throws on these and we'd wrongly report "the agent didn't write it",
 * so fall back to jsonrepair before giving up.
 * Returns null only if the file is missing or truly unrecoverable.
 */
function readJsonArtifact<T>(filePath: string): T | null {
    if (!fs.existsSync(filePath)) return null;
    let text: string;
    try {
        text = fs.readFileSync(filePath, 'utf-8');
    } catch {
        return null;
    }
    // Strip a leading/trailing markdown code fence if the agent wrapped the JSON.
    text = text
        .replace(/^\s*```(?:json5?)?\s*/i, '')
        .replace(/\s*```\s*$/, '')
        .trim();
    try {
        return JSON.parse(text) as T;
    } catch {
        try {
            const repaired = jsonrepair(text);
            console.warn(`[Harness] Artifact had invalid JSON, recovered via jsonrepair: ${filePath}`);
            return JSON.parse(repaired) as T;
        } catch (err) {
            console.warn(`[Harness] Failed to read/parse artifact even after repair: ${filePath} — ${err instanceof Error ? err.message : String(err)}`);
            return null;
        }
    }
}

// ─── Phase 1: Planning ─────────────────────────────────────────

async function runPlanningPhase(
    config: MissionHarnessConfig,
    abortSignal?: AbortSignal
): Promise<{ sprints: Array<MissionSprintRecord & { rawCriteria?: SprintCriterion[] }>; specPath: string }> {
    updateMissionPhase(config.missionId, 'planning');
    emitProgress(config, 'planning', 'Running planner agent to produce product specification');

    const artifactDir = getMissionArtifactDir(config.missionId);
    const agentCatalog = getManagedAgentCatalogPrompt(undefined, { requireDelegationEnabled: false });
    const plannerPrompt = buildPlannerPrompt(config.userBrief, artifactDir, agentCatalog);

    const { result } = await executeHarnessAgent(
        config,
        {
            description: 'Plan product specification',
            prompt: plannerPrompt,
            subagentType: 'Plan',
            agentProfileId: 'planner',
            harnessRole: 'planner',
        },
        abortSignal
    );

    if (!result.success) {
        throw new Error(`Planner failed: ${result.error || 'Unknown error'}`);
    }

    // Read sprints from the file the planner agent wrote
    const sprintsFilePath = `${artifactDir}/sprints.json`;
    const sprintList = readJsonArtifact<
        Array<{
            number: number;
            title: string;
            description: string;
            agent_id?: string;
            criteria?: SprintCriterion[];
        }>
    >(sprintsFilePath);

    if (!sprintList || sprintList.length === 0) {
        const existed = fs.existsSync(sprintsFilePath);
        throw new Error(
            existed
                ? `Planner wrote ${sprintsFilePath} but it could not be parsed as a non-empty sprint array (even after JSON repair). Check the file's structure.`
                : `Planner did not write sprints.json to ${sprintsFilePath}. Ensure the planner agent uses the Write tool.`
        );
    }

    // Also save the planner's markdown output as the spec
    const specPath = writeSpecArtifact(config.missionId, result.result);

    // Create sprint records in DB
    const sprintRecords: Array<MissionSprintRecord & { rawCriteria?: SprintCriterion[] }> = [];
    for (const s of sprintList) {
        const record = databaseService.createMissionSprint({
            missionId: config.missionId,
            sprintNumber: s.number,
            title: s.title,
            description: s.description,
            agentId: s.agent_id || null,
        });
        sprintRecords.push({
            id: record.id,
            missionId: record.missionId,
            sprintNumber: record.sprintNumber,
            title: record.title,
            description: record.description,
            agentId: record.agentId,
            status: record.status as MissionSprintRecord['status'],
            createdAt: record.createdAt,
            updatedAt: record.updatedAt,
            rawCriteria: s.criteria,
        });
    }

    // Update mission with spec artifact path
    databaseService.updateAgentMission(config.missionId, {
        specArtifactPath: specPath,
    });

    emitProgress(config, 'planning', `Planner produced ${sprintRecords.length} sprints`);
    return { sprints: sprintRecords, specPath };
}

// ─── Phase 2: Contract from Planner ─────────────────────────────

/**
 * Extract and store criteria for a sprint.
 * Criteria come directly from the planner's sprints.json — no separate negotiation.
 */
function registerSprintContract(config: MissionHarnessConfig, sprint: MissionSprintRecord, rawCriteria?: SprintCriterion[]): SprintCriterion[] {
    // Normalize criteria (or create a fallback)
    const criteria =
        rawCriteria && rawCriteria.length > 0
            ? rawCriteria.map((c, i) => ({
                  id: c.id || `c${i + 1}`,
                  description: c.description,
                  threshold: typeof c.threshold === 'number' ? c.threshold : 70,
                  weight: typeof c.weight === 'number' ? c.weight : 1,
                  // Provenance survives into the contract so evaluator prompts and
                  // post-hoc audits can tell user-stated criteria from planner additions.
                  ...(c.source === 'user' || c.source === 'planner' ? { source: c.source } : {}),
              }))
            : [
                  {
                      id: 'c1',
                      description: `Sprint ${sprint.sprintNumber} "${sprint.title}" is fully implemented and working`,
                      threshold: 70,
                      weight: 2,
                  },
              ];

    // Store contract in DB
    databaseService.createSprintContract({
        sprintId: sprint.id,
        version: 1,
        criteria,
        status: 'agreed',
    });

    // Write artifact for agents to reference
    writeContractArtifact(config.missionId, sprint.sprintNumber, 1, criteria);

    return criteria;
}

// ─── Phase 3: Generation ────────────────────────────────────────

async function runGeneration(
    config: MissionHarnessConfig,
    sprint: MissionSprintRecord,
    criteria: SprintCriterion[],
    attemptNumber: number,
    priorFeedback: { grades: SprintGrade[]; feedbackSummary: string | null; attemptNumber: number } | null,
    abortSignal?: AbortSignal
): Promise<string> {
    updateMissionPhase(config.missionId, 'generating', sprint.id);
    emitProgress(config, 'generating', `Sprint ${sprint.sprintNumber} attempt ${attemptNumber}`, {
        sprintNumber: sprint.sprintNumber,
        attemptNumber,
    });

    const missionDir = getMissionArtifactDir(config.missionId);
    const specPath = `${missionDir}/spec.md`;
    const contractPath = `${missionDir}/sprints/sprint-${sprint.sprintNumber}/contract.json`;
    const prevEvalPath = priorFeedback ? `${missionDir}/sprints/sprint-${sprint.sprintNumber}/evaluation-${priorFeedback.attemptNumber}.json` : undefined;

    const generatorPrompt = buildGeneratorPrompt(sprint, criteria, { specPath, contractPath, prevEvalPath }, priorFeedback);

    const { result } = await executeHarnessAgent(
        config,
        {
            description: `Build Sprint ${sprint.sprintNumber} (attempt ${attemptNumber})`,
            prompt: generatorPrompt,
            subagentType: 'coder',
            agentProfileId: sprint.agentId || 'developer',
            harnessRole: 'generator',
            sprintId: sprint.id,
            attemptNumber,
        },
        abortSignal
    );

    // Write generator output artifact
    writeGeneratorArtifact(config.missionId, sprint.sprintNumber, attemptNumber, result.result || result.error || '');

    if (!result.success) {
        throw new Error(`Generator failed on Sprint ${sprint.sprintNumber} attempt ${attemptNumber}: ${result.error}`);
    }

    return result.result;
}

// ─── Phase 4: Evaluation ────────────────────────────────────────

interface EvaluationResult {
    grades: SprintGrade[];
    overallPassed: boolean;
    feedbackSummary: string | null;
}

async function runEvaluation(
    config: MissionHarnessConfig,
    sprint: MissionSprintRecord,
    criteria: SprintCriterion[],
    attemptNumber: number,
    contractId: string,
    abortSignal?: AbortSignal
): Promise<EvaluationResult> {
    updateMissionPhase(config.missionId, 'evaluating', sprint.id);
    emitProgress(config, 'evaluating', `Evaluating Sprint ${sprint.sprintNumber} attempt ${attemptNumber}`, {
        sprintNumber: sprint.sprintNumber,
        attemptNumber,
    });

    const missionDir = getMissionArtifactDir(config.missionId);
    const specPath = `${missionDir}/spec.md`;
    const evalFilePath = `${missionDir}/sprints/sprint-${sprint.sprintNumber}/evaluation-${attemptNumber}.json`;

    const evaluatorPrompt = buildEvaluatorPrompt(sprint, criteria, { specPath }, evalFilePath);

    // The report name repeats when a mission resumes; clear it so only this run's report can be read.
    fs.rmSync(evalFilePath, { force: true });

    const { result } = await executeHarnessAgent(
        config,
        {
            description: `Evaluate Sprint ${sprint.sprintNumber} (attempt ${attemptNumber})`,
            prompt: evaluatorPrompt,
            subagentType: 'general-purpose',
            agentProfileId: 'evaluator',
            harnessRole: 'evaluator',
            sprintId: sprint.id,
            attemptNumber,
        },
        abortSignal
    );

    // Read evaluation from the file the evaluator wrote
    const evalData = result.success ? readJsonArtifact<EvaluationResult>(evalFilePath) : null;
    const { grades, overallPassed, feedbackSummary } = settleEvaluation(criteria, result, evalData, evalFilePath);

    // Also write via harnessArtifacts for consistency
    writeEvaluationArtifact(config.missionId, sprint.sprintNumber, attemptNumber, grades, overallPassed, feedbackSummary);

    // Store evaluation in DB
    databaseService.createSprintEvaluation({
        sprintId: sprint.id,
        contractId,
        attemptNumber,
        grades,
        overallPassed,
        feedbackSummary,
    });

    const passedCount = grades.filter(g => g.passed).length;
    emitProgress(
        config,
        'evaluating',
        `Sprint ${sprint.sprintNumber} attempt ${attemptNumber}: ${passedCount}/${grades.length} criteria passed${overallPassed ? ' ✓' : ' ✗'}`,
        { sprintNumber: sprint.sprintNumber, attemptNumber }
    );

    return { grades, overallPassed, feedbackSummary };
}

// ─── Sprint Loop ────────────────────────────────────────────────

async function runSprint(
    config: MissionHarnessConfig,
    sprint: MissionSprintRecord,
    sprintCriteria: SprintCriterion[] | undefined,
    maxIterations: number,
    abortSignal?: AbortSignal
): Promise<{ passed: boolean; attempts: number }> {
    // Mark sprint as active
    databaseService.updateMissionSprint(sprint.id, { status: 'active' });

    // Register contract from planner-provided criteria (no separate negotiation)
    const criteria = registerSprintContract(config, sprint, sprintCriteria);

    // Get the agreed contract record
    const contractRecord = databaseService.getActiveContractForSprint(sprint.id);
    const contractId = contractRecord?.id || 'unknown';

    let priorFeedback: { grades: SprintGrade[]; feedbackSummary: string | null; attemptNumber: number } | null = null;

    for (let attempt = 1; attempt <= maxIterations; attempt++) {
        if (abortSignal?.aborted) {
            throw new Error('Harness cancelled');
        }

        // Step 2: Generation (output written to artifact file, evaluator reads it)
        await runGeneration(config, sprint, criteria, attempt, priorFeedback, abortSignal);

        // Step 3: Evaluation
        const evaluation = await runEvaluation(config, sprint, criteria, attempt, contractId, abortSignal);

        if (evaluation.overallPassed) {
            databaseService.updateMissionSprint(sprint.id, { status: 'passed' });
            return { passed: true, attempts: attempt };
        }

        // Prepare feedback for next iteration
        priorFeedback = {
            grades: evaluation.grades,
            feedbackSummary: evaluation.feedbackSummary,
            attemptNumber: attempt,
        };

        emitProgress(config, 'generating', `Sprint ${sprint.sprintNumber} attempt ${attempt} failed, retrying...`, {
            sprintNumber: sprint.sprintNumber,
            attemptNumber: attempt,
        });
    }

    // All iterations exhausted
    databaseService.updateMissionSprint(sprint.id, { status: 'failed' });
    return { passed: false, attempts: maxIterations };
}

// ─── Main Harness Entry Point ───────────────────────────────────

export async function runMissionHarness(config: MissionHarnessConfig): Promise<{
    success: boolean;
    result: string;
    error?: string;
}> {
    const abortController = new AbortController();
    activeHarnesses.set(config.missionId, abortController);

    const maxIterations = config.maxIterationsPerSprint || DEFAULT_MAX_ITERATIONS;

    // Set up the mission for harness mode
    try {
        databaseService.updateAgentMission(config.missionId, {
            harnessMode: 'sprint-harness',
            maxIterations,
            currentPhase: 'planning',
        });
    } catch (err) {
        console.warn('[Harness] Failed to set harness mode on mission:', err);
    }

    try {
        // Phase 1: Planning — OR resume. If this mission was already planned by an earlier run
        // that exited mid-way (its plan + per-sprint statuses are persisted), reuse them and
        // skip the planner entirely instead of re-planning from scratch.
        let sprints: Array<MissionSprintRecord & { rawCriteria?: SprintCriterion[] }>;
        const existingSprints = databaseService.getSprintsByMissionId(config.missionId);
        if (existingSprints.length > 0) {
            const artifactDir = getMissionArtifactDir(config.missionId);
            const planList = readJsonArtifact<Array<{ number: number; criteria?: SprintCriterion[] }>>(`${artifactDir}/sprints.json`) || [];
            const criteriaByNumber = new Map<number, SprintCriterion[] | undefined>(planList.map(s => [s.number, s.criteria]));
            sprints = existingSprints.map(s => {
                let status = s.status as MissionSprintRecord['status'];
                // A carried-over "passed" must be backed by evidence: at least one recorded
                // evaluation with overallPassed. Status alone has lied before (stale rows from
                // interrupted runs) and let a resume report PASSED without running anything —
                // no evidence, no skip: re-run the sprint.
                if (status === 'passed') {
                    try {
                        const evals = databaseService.getEvaluationsBySprintId(s.id);
                        if (!evals.some(e => Boolean(e.overallPassed))) {
                            console.warn(`[Harness] Sprint ${s.sprintNumber} is marked passed but has no passing evaluation on record — re-running it.`);
                            databaseService.updateMissionSprint(s.id, { status: 'pending' });
                            status = 'pending';
                        }
                    } catch (err) {
                        console.warn('[Harness] Failed to verify sprint evaluations, keeping recorded status:', err);
                    }
                }
                return {
                    id: s.id,
                    missionId: s.missionId,
                    sprintNumber: s.sprintNumber,
                    title: s.title,
                    description: s.description,
                    agentId: s.agentId,
                    status,
                    createdAt: s.createdAt,
                    updatedAt: s.updatedAt,
                    rawCriteria: criteriaByNumber.get(s.sprintNumber),
                };
            });
            const passedCount = sprints.filter(s => s.status === 'passed').length;
            const resumeFrom = sprints.find(s => s.status !== 'passed');
            emitProgress(
                config,
                'planning',
                `Resuming mission — ${passedCount}/${sprints.length} sprints already passed${resumeFrom ? `, continuing from sprint ${resumeFrom.sprintNumber}` : ''}`
            );
            updateMissionPhase(config.missionId, 'generating');
        } else {
            sprints = (await runPlanningPhase(config, abortController.signal)).sprints;
        }

        if (sprints.length === 0) {
            throw new Error('Planner produced no sprints');
        }

        // Phase 2-3-4: Sprint loop
        const sprintResults: Array<{ sprint: MissionSprintRecord; passed: boolean; attempts: number }> = [];

        for (const sprint of sprints) {
            if (abortController.signal.aborted) {
                break;
            }

            // Resume: a sprint already passed by an earlier run is done — don't re-run it.
            if (sprint.status === 'passed') {
                sprintResults.push({ sprint, passed: true, attempts: 0 });
                continue;
            }

            const result = await runSprint(config, sprint, sprint.rawCriteria, maxIterations, abortController.signal);
            sprintResults.push({ sprint, ...result });

            // Halt on failure (default policy)
            if (!result.passed) {
                emitProgress(config, 'failed', `Sprint ${sprint.sprintNumber} failed after ${result.attempts} attempts. Halting.`, {
                    sprintNumber: sprint.sprintNumber,
                });
                break;
            }
        }

        // Mark remaining sprints as skipped if we halted early
        const processedIds = new Set(sprintResults.map(r => r.sprint.id));
        for (const sprint of sprints) {
            if (!processedIds.has(sprint.id)) {
                databaseService.updateMissionSprint(sprint.id, { status: 'skipped' });
            }
        }

        // Phase 5: Completion
        const allPassed = sprintResults.every(r => r.passed);
        const summaryText = buildMissionSummary(config.userBrief.slice(0, 200), sprintResults);
        writeSummaryArtifact(config.missionId, summaryText);

        const finalPhase: HarnessPhase = allPassed ? 'completed' : 'failed';
        updateMissionPhase(config.missionId, finalPhase);

        databaseService.updateAgentMission(config.missionId, {
            status: allPassed ? 'completed' : 'failed',
        });

        const passedCount = sprintResults.filter(r => r.passed).length;
        const resultMsg = `Mission ${allPassed ? 'completed' : 'partially completed'}: ${passedCount}/${sprints.length} sprints passed.`;

        emitProgress(config, finalPhase, resultMsg);

        return {
            success: allPassed,
            result: resultMsg + '\n\n' + summaryText,
            error: allPassed ? undefined : `${sprints.length - passedCount} sprint(s) failed`,
        };
    } catch (err) {
        const errorMsg = err instanceof Error ? err.message : String(err);
        console.error('[Harness] Mission failed:', errorMsg);

        updateMissionPhase(config.missionId, 'failed');
        databaseService.updateAgentMission(config.missionId, {
            status: 'failed',
        });

        return {
            success: false,
            result: '',
            error: errorMsg,
        };
    } finally {
        activeHarnesses.delete(config.missionId);
    }
}

export function cancelMissionHarness(missionId: string): boolean {
    const controller = activeHarnesses.get(missionId);
    if (controller) {
        controller.abort();
        activeHarnesses.delete(missionId);
        return true;
    }
    return false;
}

export function isHarnessRunning(missionId: string): boolean {
    return activeHarnesses.has(missionId);
}
