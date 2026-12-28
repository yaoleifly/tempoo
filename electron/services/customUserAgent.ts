/**
 * Custom-provider User-Agent authority (alma-releases#62).
 *
 * The AI SDK's openai-compatible provider appends its own identifier to the
 * User-Agent via withUserAgentSuffix ("… ai-sdk/openai-compatible/x.y.z") —
 * even when the user explicitly configured a User-Agent in the provider's
 * custom headers. Some upstreams 403 requests carrying that SDK identifier,
 * which surfaced as silent empty responses. When the user configures a
 * User-Agent themselves, their value must be what actually goes on the wire.
 */

/** The explicitly configured User-Agent from a custom-headers map, if any. */
export function pickCustomUserAgent(customHeaders: Record<string, string> | undefined): string | undefined {
    if (!customHeaders) return undefined;
    for (const [key, value] of Object.entries(customHeaders)) {
        if (key.toLowerCase() === 'user-agent' && typeof value === 'string' && value.trim()) return value;
    }
    return undefined;
}

/**
 * Force the configured User-Agent onto a fetch init, REPLACING whatever the
 * SDK merged in (including its appended suffix). No-op when the provider has
 * no explicit User-Agent.
 */
export function forceCustomUserAgent(init: RequestInit | undefined, customUserAgent: string | undefined): RequestInit | undefined {
    if (!customUserAgent) return init;
    const headers = new Headers((init?.headers as HeadersInit | undefined) ?? {});
    headers.set('user-agent', customUserAgent);
    return { ...init, headers };
}

/**
 * next with the User-Agent from customHeaders forced onto every request; next
 * itself when none is configured. Every model a custom provider builds sends
 * through this (weeme on Discord: the chat's own models didn't).
 */
export function withCustomUserAgent(customHeaders: Record<string, string> | undefined, next: typeof fetch): typeof fetch {
    const userAgent = pickCustomUserAgent(customHeaders);
    if (!userAgent) return next;
    return (input, init) => next(input, forceCustomUserAgent(init, userAgent));
}
