/**
 * A provider's customHeaders column stores a JSON string, and every reader
 * JSON.parse()s it. The settings UI sends that string, but API callers
 * naturally send an object (`{"x-opencode-session": "..."}`) — bound as-is
 * into the text column, that crashed the write with better-sqlite3's
 * "Too few parameter values were provided" and POST /api/providers 500'd.
 * Normalize at the write boundary: plain objects become their JSON string,
 * anything else that is not a string or null is rejected clearly.
 *
 * Strings pass through unvalidated on purpose: stored values that do not
 * parse are already tolerated by readers (they ignore them), so rejecting
 * them here would break existing data for no gain.
 */
export function normalizeProviderCustomHeaders(value: unknown): string | null {
    if (value === null || value === undefined) return null;
    if (typeof value === 'string') return value;
    if (typeof value === 'object' && !Array.isArray(value)) {
        const proto = Object.getPrototypeOf(value);
        if (proto !== Object.prototype && proto !== null) {
            throw new Error('customHeaders must be a JSON string or an object of header name/value strings');
        }
        const headers: Record<string, string> = Object.create(null);
        for (const [key, headerValue] of Object.entries(value as Record<string, unknown>)) {
            if (typeof headerValue !== 'string') {
                throw new Error(`customHeaders["${key}"] must be a string`);
            }
            headers[key] = headerValue;
        }
        return JSON.stringify(headers);
    }
    throw new Error('customHeaders must be a JSON string or an object of header name/value strings');
}
