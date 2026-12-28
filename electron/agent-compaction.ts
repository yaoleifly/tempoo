import type { UIMessage } from 'ai';

/** The title codex-acp and claude-agent-acp give the tool call. */
const AGENT_COMPACTION_TOOL = 'Compact conversation';

/**
 * Whether a part is the agent's own finished compaction. A subagent's
 * (parentToolCallId) empties only the subagent's context.
 */
function isAgentCompaction(part: unknown): boolean {
    const p = part as { type?: unknown; state?: unknown; toolName?: unknown; parentToolCallId?: unknown } | null;
    if (!p || p.state !== 'output-available' || p.parentToolCallId) return false;
    if (p.type === 'dynamic-tool') return p.toolName === AGENT_COMPACTION_TOOL;
    return p.type === `tool-${AGENT_COMPACTION_TOOL}`;
}

/**
 * What followed the agent's last compaction, or `messages` itself when there
 * was none. An agent that keeps its own context (Codex, Claude Code) also
 * compacts it by itself, in the middle of a reply, and reports that as a tool
 * call. Everything before the call has left the agent's context, but it is
 * still in Alma's rows.
 */
export function messagesSinceAgentCompaction(messages: UIMessage[]): UIMessage[] {
    for (let i = messages.length - 1; i >= 0; i--) {
        const message = messages[i];
        if (message.role !== 'assistant' || !Array.isArray(message.parts)) continue;
        const at = message.parts.findLastIndex(isAgentCompaction);
        if (at >= 0) return [{ ...message, parts: message.parts.slice(at + 1) }, ...messages.slice(i + 1)];
    }
    return messages;
}
