/**
 * What a permission card calls the tool. CodeBuddy sends neither a title nor a
 * kind, only its own name for the tool; its cards said "Unknown Tool".
 */
export function acpPermissionToolName(toolCall: { title?: string | null; kind?: string | null; _meta?: unknown }): string {
    const named = (toolCall._meta as Record<string, unknown> | null | undefined)?.['codebuddy.ai/toolName'];
    return toolCall.title || (typeof named === 'string' && named) || toolCall.kind || 'Unknown Tool';
}
