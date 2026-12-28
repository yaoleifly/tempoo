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

/**
 * The side field of a request that branches a thread into a side chat: true,
 * or {run}. undefined when it is to be an ordinary branch. The record itself
 * (metadata.side {parent, base, run}) is server-go/internal/sidechat's.
 */
export function askedSideChat(v: unknown): { run: boolean } | undefined {
    if (v === true) return { run: false };
    if (!v || typeof v !== 'object' || Array.isArray(v)) return undefined;
    return { run: (v as { run?: unknown }).run === true };
}
