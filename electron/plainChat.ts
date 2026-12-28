/**
 * A plain chat: a turn for which the user switched everything off — no tool,
 * no MCP server, no skill they picked, no Artifacts. It is sent no tools at
 * all and the short system prompt (turn-prompt.ts PLAIN_CHAT_PROMPT). Alma
 * used to add ten tools and its whole agent prompt to it anyway, and a small
 * local model answers worse with those than on its own (X: @SatoshiSilk).
 *
 * Go's twin: server-go/internal/turnprep/plainchat.go. Both read
 * testdata/plainchat.json there.
 */

interface PlainChatRequest {
    /** The send's own tools and MCP servers. */
    toolKeys?: unknown;
    enabledMCPServerIds?: unknown;
    /** Who started the turn, when it was not the user's send. */
    source?: unknown;
    /** The model is an ACP agent's. */
    acp?: boolean;
    headless?: boolean;
    isolated?: boolean;
    cron?: boolean;
    lead?: boolean;
    /** The thread's Artifacts are on. */
    artifacts?: boolean;
    threadSkillIds?: unknown;
    /** The history the model gets. */
    messages?: readonly { parts?: readonly { type?: string }[] }[];
    /** isClaudeModel of the turn's model. */
    claude?: boolean;
}

const emptyList = (value: unknown): boolean => Array.isArray(value) && value.length === 0;

export function isPlainChat(req: PlainChatRequest): boolean {
    if (!emptyList(req.toolKeys) || !emptyList(req.enabledMCPServerIds)) return false;
    // A turn somebody else started keeps what it had.
    if (req.source) return false;
    if (req.acp || req.headless || req.isolated || req.cron || req.lead || req.artifacts) return false;
    if (Array.isArray(req.threadSkillIds) && req.threadSkillIds.length > 0) return false;
    // A Claude request with tool calls in its history needs its tools list.
    return !(req.claude && (req.messages ?? []).some(hasToolPart));
}

/** The request goes out in Anthropic's format, or to a Claude model behind another one. */
export function isClaudeModel(providerType: string, apiFormat: string, modelId: string): boolean {
    return (
        providerType === 'anthropic' ||
        providerType === 'claude-subscription' ||
        (providerType === 'custom' && apiFormat === 'anthropic') ||
        modelId.toLowerCase().includes('claude')
    );
}

function hasToolPart(message: { parts?: readonly { type?: string }[] }): boolean {
    return (message.parts ?? []).some(p => p?.type === 'dynamic-tool' || p?.type?.startsWith('tool-') === true);
}
