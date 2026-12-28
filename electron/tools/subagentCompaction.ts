/**
 * Mid-turn context compaction for general-purpose subagents.
 *
 * A Task subagent is one long `streamText` loop with no user messages in
 * between: every tool result piles onto the same request until the provider
 * rejects it. The main chat loop compacts inside `prepareStep`
 * (server.ts, `[AutoCompact:prepareStep]`); subagents had nothing, so a
 * delegation that read a dozen files simply overflowed the model's window.
 *
 * This is the same trigger arithmetic the parent uses, reduced to what a
 * subagent needs: no DB rows to mark, no indicator to persist — the
 * compacted list only has to carry forward through the SDK, which it does
 * because `streamText` feeds the next step from the messages `prepareStep`
 * returned plus that step's own response.
 */
import type { LanguageModel, ModelMessage, StepResult, ToolSet } from 'ai';
import { compactModelMessages, compactionTargetTokenLimit, estimateModelMessagesTokens, wireToEstimateRatio } from '../context-compactor';
import { OUTPUT_TOKEN_MAX, computeTotalContextTokens, estimateTokensFromText, isToolHandoffUsage, isOverflow, type TokenUsage } from '../token-counter';
import { thrashReArmThresholdTokens } from '../turn-compact-decide';

/** Same anti-thrash spacing as the parent loop. */
const MIN_STEPS_BETWEEN_COMPACTIONS = 2;

export interface SubagentCompactionConfig {
    /** Prefix for log lines (task id). */
    label: string;
    /** Effective context window of the execution model. */
    contextWindow: number;
    /** Model's max output tokens; bounds the output reserve. */
    outputLimit?: number;
    /** Auto-compact threshold in percent of the window (1–95). */
    thresholdPercent: number;
    /** Conversational turns the compactor always keeps. */
    keepRecentMessages: number;
    /** The subagent's instructions — fixed overhead on every request. */
    systemPrompt: string;
    /** Estimated size of the serialized tool definitions. */
    toolDefinitionTokens: number;
    /** Model that writes the summary. */
    summaryModel: LanguageModel;
    /** Test seam. */
    compact?: typeof compactModelMessages;
    log?: (line: string) => void;
}

export interface SubagentCompactionStepArgs {
    steps: StepResult<ToolSet>[];
    stepNumber: number;
    messages: ModelMessage[];
    /** Force reactive compaction after a provider context-length refusal (bypass cooldown/trigger/suspend). */
    force?: boolean;
    /** Clamped context window learned from a provider refusal, when smaller than config.contextWindow. */
    contextWindowOverride?: number;
}

/**
 * Tokens the previous request measured, plus what its tool results added.
 * Mirrors the calibrated estimate in the parent loop: the provider's own
 * usage prices everything it was sent and produced, so only the last step's
 * tool messages are new. Falls back to the character heuristic on step 0 or
 * when the provider reported no usage.
 */
export function estimateSubagentContextTokens(
    args: SubagentCompactionStepArgs,
    config: Pick<SubagentCompactionConfig, 'systemPrompt' | 'toolDefinitionTokens'>
): { current: number; heuristic: number; previous: number; lastStepToolTokens: number; handoff: boolean; usage: TokenUsage | undefined } {
    const heuristic = estimateModelMessagesTokens(args.messages, true) + estimateTokensFromText(config.systemPrompt) + config.toolDefinitionTokens + 50;
    const lastStep = args.steps[args.steps.length - 1];
    const stepUsage = lastStep?.usage;
    const lastStepToolMessages = (lastStep?.response?.messages ?? []).filter(message => message.role === 'tool');
    const handoff = isToolHandoffUsage(stepUsage, lastStepToolMessages);
    const usage: TokenUsage | undefined = !handoff && stepUsage?.inputTokens
        ? {
              inputTokens: stepUsage.inputTokens,
              outputTokens: stepUsage.outputTokens || 0,
              cacheReadTokens: stepUsage.inputTokenDetails?.cacheReadTokens || 0,
          }
        : undefined;
    const previous = usage ? computeTotalContextTokens(usage.inputTokens, usage.outputTokens, usage.cacheReadTokens) : 0;
    const lastStepToolTokens = estimateModelMessagesTokens(lastStepToolMessages, true);
    const current = usage ? previous + lastStepToolTokens + 50 : heuristic;
    return { current, heuristic, previous, lastStepToolTokens, handoff, usage };
}

/** Token count at which a step compacts before it is sent. */
export function subagentCompactionTrigger(contextWindow: number, thresholdPercent: number, outputLimit?: number): number {
    const outputReserve = Math.min(outputLimit ?? OUTPUT_TOKEN_MAX, OUTPUT_TOKEN_MAX);
    const percent = Math.max(1, Math.min(thresholdPercent || 80, 95));
    return Math.floor(Math.max(1, Math.min(contextWindow * (percent / 100), contextWindow - outputReserve)));
}

/**
 * Build the `prepareStep` hook. Returns the compacted message list when the
 * next request would cross the threshold, `undefined` otherwise so the
 * caller can fall through to its other per-step rewrites.
 */
export function createSubagentCompactionStep(config: SubagentCompactionConfig) {
    const compact = config.compact ?? compactModelMessages;
    const log = config.log ?? ((line: string) => console.log(line));
    const tag = `[Agent:AutoCompact ${config.label}]`;
    const fixedOverheadTokens = estimateTokensFromText(config.systemPrompt) + config.toolDefinitionTokens;
    const trigger = subagentCompactionTrigger(config.contextWindow, config.thresholdPercent, config.outputLimit);
    const thresholdPct = Math.max(1, Math.min(config.thresholdPercent || 80, 95));
    let lastCompactionStep = Number.NEGATIVE_INFINITY;
    let verifyAfterCompaction = false;
    let suspended = false;
    let suspendedAtTokens = 0;

    return async (args: SubagentCompactionStepArgs): Promise<ModelMessage[] | undefined> => {
        const force = args.force === true;
        const effectiveWindow =
            typeof args.contextWindowOverride === 'number' && Number.isFinite(args.contextWindowOverride) && args.contextWindowOverride > 0
                ? Math.min(config.contextWindow, args.contextWindowOverride)
                : config.contextWindow;
        // Step 0 is the bare task prompt; nothing has accumulated yet.
        if (!force && args.stepNumber === 0) return undefined;
        const inCooldown = args.stepNumber - lastCompactionStep < MIN_STEPS_BETWEEN_COMPACTIONS;
        if (!force && inCooldown && !verifyAfterCompaction) return undefined;

        const { current, heuristic, previous, lastStepToolTokens, handoff, usage } = estimateSubagentContextTokens(args, config);
        if (!force) {
            // Post-compaction convergence breaker (mirrors server-go subagentCompactThrash,
            // Discord: xiaoyumuxi): inspect the first real provider usage after compaction
            // (even during the 2-step cooldown) and suspend if usage stays >= trigger.
            if (verifyAfterCompaction && usage) {
                verifyAfterCompaction = false;
                if (previous >= trigger) {
                    suspended = true;
                    suspendedAtTokens = previous;
                    log(
                        `${tag} Step ${args.stepNumber}: post-compaction usage is still ${previous} of ${config.contextWindow} ` +
                            `(>= trigger ${trigger}) — suspending subagent auto-compaction to prevent thrashing`
                    );
                    return undefined;
                }
            }
            if (inCooldown) return undefined;
            if (suspended && !handoff) {
                const cw = config.contextWindow;
                const usagePct = cw > 0 ? (current / cw) * 100 : 0;
                const reArmAt = thrashReArmThresholdTokens(cw, suspendedAtTokens);
                if (usagePct < thresholdPct - 10) {
                    suspended = false;
                    suspendedAtTokens = 0;
                } else if (reArmAt > 0 && current >= reArmAt) {
                    log(
                        `${tag} Step ${args.stepNumber}: context grew to ${Math.round(current)} tokens ` +
                            `(suspended at ${Math.round(suspendedAtTokens)}, re-arm at ${Math.round(reArmAt)}); re-arming subagent auto-compaction`
                    );
                    suspended = false;
                    suspendedAtTokens = 0;
                } else if (suspendedAtTokens <= 0 && usagePct >= 90 && usagePct >= thresholdPct + 10) {
                    log(`${tag} Step ${args.stepNumber}: usage reached ${usagePct.toFixed(1)}% (>= 90% safety ceiling); re-arming suspended subagent auto-compaction`);
                    suspended = false;
                    suspendedAtTokens = 0;
                } else {
                    return undefined;
                }
            }
            if (usage) {
                log(
                    `${tag} Step ${args.stepNumber}: previous request measured ${previous} tokens ` +
                        `(in=${usage.inputTokens}, cacheRead=${usage.cacheReadTokens}, out=${usage.outputTokens}) of ${config.contextWindow}`
                );
            }
            const previousRequestOverflowed = usage ? isOverflow(usage, config.contextWindow, config.outputLimit, true) : false;
            if (current < trigger && !previousRequestOverflowed) return undefined;
        }

        const wireRatio = usage ? wireToEstimateRatio(previous, heuristic - lastStepToolTokens) : 1;
        let targetTokenLimit = compactionTargetTokenLimit(effectiveWindow, fixedOverheadTokens, wireRatio, config.thresholdPercent);
        if (force && typeof args.contextWindowOverride === 'number' && Number.isFinite(args.contextWindowOverride) && args.contextWindowOverride > 0) {
            targetTokenLimit = Math.min(targetTokenLimit, Math.max(4_000, Math.floor(effectiveWindow * 0.65) - fixedOverheadTokens));
        }
        log(
            `${tag} Step ${args.stepNumber}: ${force ? 'reactive compaction after context-length refusal' : `current=${current} (heuristic ${heuristic}), previous=${previous}, trigger=${trigger}`}, ` +
                `contextWindow=${effectiveWindow}; compacting ${args.messages.length} messages...`
        );
        try {
            const keepRecent = Math.max(config.keepRecentMessages || 4, 2);
            let result = await compact(args.messages, config.systemPrompt, {
                targetTokenLimit,
                keepRecentMessages: keepRecent,
                wireSafeBinary: true,
                model: config.summaryModel,
                onProgress: (stage, message) => log(`${tag} ${stage}: ${message}`),
            });
            if (!result && force && keepRecent > 1) {
                result = await compact(args.messages, config.systemPrompt, {
                    targetTokenLimit,
                    keepRecentMessages: 1,
                    wireSafeBinary: true,
                    model: config.summaryModel,
                    onProgress: (stage, message) => log(`${tag} ${stage}: ${message}`),
                });
            }
            if (!result) {
                log(`${tag} Step ${args.stepNumber}: nothing to compact`);
                return undefined;
            }
            lastCompactionStep = args.stepNumber;
            suspended = false;
            suspendedAtTokens = 0;
            verifyAfterCompaction = true;
            log(
                `${tag} Step ${args.stepNumber}: compacted ${result.compactedCount} of ${args.messages.length} messages ` +
                    `(${result.originalTokenCount} -> ${result.compactedTokenCount} estimated tokens, ${result.messages.length} messages sent)`
            );
            return result.messages;
        } catch (error) {
            // The compactor already falls back to a deterministic summary when
            // the model fails; anything past that is a bug, and the step must
            // still go out rather than kill the whole delegation.
            log(`${tag} Step ${args.stepNumber}: compaction failed, sending uncompacted messages: ${error instanceof Error ? error.message : String(error)}`);
            return undefined;
        }
    };
}
