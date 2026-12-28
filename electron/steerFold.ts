import type { ModelMessage } from 'ai';

/** The request a step of a call was sent with, and the number of that step. */
export interface SentStep {
    step: number;
    messages: ModelMessage[];
}

/**
 * What a call that continues a turn (a steering message, the
 * attempt-completion retry, auto-continue) sends again before its own message.
 *
 * It is the latest step's request as it went out, plus what that step
 * answered. A compaction in the middle of a turn replaces the history only in
 * the step requests, so `current` plus every response would bring the history
 * from before the compaction back: the context jumped from 48k to 254k tokens
 * on an 11-character message and was compacted all over again (Discord: Swann;
 * the Go runner had the same fault, Discord: iamguantik).
 *
 * A request whose step never finished already holds every answer before it, so
 * nothing is added to it.
 */
export function continuationBase(
    current: ModelMessage[],
    response: ModelMessage[],
    sent: SentStep | undefined,
    steps: ReadonlyArray<{ response?: { messages?: ModelMessage[] } }>
): ModelMessage[] {
    if (!sent || steps.length === 0 || sent.step > steps.length) return [...current, ...response];
    const answers = steps.slice(sent.step).map(step => step.response?.messages);
    if (answers.some(messages => !messages)) return [...current, ...response];
    return [...sent.messages, ...answers.flatMap(messages => messages ?? [])];
}

/**
 * The prompt for the call that continues a turn after the user steered it.
 *
 * Normally the model's output so far goes in before the user's messages
 * (`base`, see continuationBase).
 * An ACP agent (Claude Code over ACP) is different: it runs its tools itself
 * and keeps the conversation in its own session, so its tool calls come back
 * with no tool results. Putting them before a user message made the AI SDK
 * refuse the prompt ("Tool results are missing for tool calls …", Discord:
 * ferock). The ACP session already has that output, so only the user's
 * messages are sent, as the ACP denial continuation does.
 */
export function steeredPrompt(current: ModelMessage[], base: ModelMessage[], steers: ModelMessage[], isAcp: boolean): ModelMessage[] {
    return isAcp ? [...current, ...steers] : [...base, ...steers];
}
