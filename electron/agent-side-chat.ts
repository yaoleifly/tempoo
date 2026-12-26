/**
 * A chat opened beside a coding agent's session (metadata.sideChat {host,
 * pane, session, agent, cwd, title}). It is reached from that session and
 * from search; the list of the user's own chats leaves it out. Mirrors
 * server-go/internal/sidechat, which writes the mark.
 */
export function isAgentSideChat(t: { metadata?: unknown }): boolean {
    const side = (t.metadata as Record<string, unknown> | null | undefined)?.sideChat;
    return side !== undefined && side !== null;
}
