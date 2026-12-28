/**
 * Drop prompt-cache markers for GPT Chat tool loops and endpoints that refuse them.
 *
 * Alma marks the system prompt and the last messages with `cache_control`
 * (PROMPT_CACHE_PROVIDER_OPTIONS.openaiCompatible), which Anthropic-backed
 * gateways turn into prompt caching. It is not an OpenAI field, and a strict
 * upstream behind the same gateway rejects the whole request: Mistral through
 * Magpie answered 422 "messages[0].system.cache_control — Extra inputs are not
 * permitted" (Discord: dalek), and the only way out was the
 * ALMA_NO_OPENAI_CACHE_CONTROL environment variable, for every provider.
 *
 * So when a request that carried the marker fails with a 4xx whose body names
 * it, the same request is sent once more without it, and that endpoint and
 * model are sent none from then on (until the server restarts).
 */

const refused = new Set<string>();

function endpointKey(input: Parameters<typeof fetch>[0], model: unknown): string {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
    return `${url}\u0000${typeof model === 'string' ? model : ''}`;
}

/** Removes every `cache_control` from the request's messages; whether there was any. */
export function stripCacheControl(body: Record<string, unknown>): boolean {
    const messages = body.messages;
    if (!Array.isArray(messages)) return false;
    let found = false;
    for (const m of messages) {
        if (!m || typeof m !== 'object') continue;
        if ('cache_control' in m) {
            delete (m as Record<string, unknown>).cache_control;
            found = true;
        }
        for (const field of ['content', 'tool_calls']) {
            const parts = (m as Record<string, unknown>)[field];
            if (!Array.isArray(parts)) continue;
            for (const part of parts) {
                if (part && typeof part === 'object' && 'cache_control' in part) {
                    delete (part as Record<string, unknown>).cache_control;
                    found = true;
                }
            }
        }
    }
    return found;
}

/** The first `data:` line of an event stream, once a whole one has arrived. */
function firstDataLine(text: string): string | undefined {
    const end = text.lastIndexOf('\n');
    if (end < 0) return undefined;
    for (const line of text.slice(0, end).split('\n')) {
        const t = line.replace(/\r$/, '');
        if (t.startsWith('data:')) return t.slice(5).trim();
    }
    return undefined;
}

/**
 * Reads an event stream up to its first event: whether that event is an
 * error naming cache_control, and else the response, unchanged to its reader.
 */
async function peekStreamError(res: Response): Promise<{ refused: boolean; res: Response }> {
    if (!res.body || !/text\/event-stream/i.test(res.headers.get('content-type') ?? '')) return { refused: false, res };
    const reader = res.body.getReader();
    const chunks: Uint8Array[] = [];
    const dec = new TextDecoder();
    let text = '';
    let first: string | undefined;
    for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        chunks.push(value);
        text += dec.decode(value, { stream: true });
        first = firstDataLine(text);
        if (first !== undefined || text.length > 1 << 16) break;
    }
    if (first !== undefined && /cache_control/i.test(first)) {
        let isError = false;
        try {
            const ev = JSON.parse(first) as Record<string, unknown>;
            isError = !!ev && typeof ev === 'object' && ('error' in ev || ev.type === 'error');
        } catch {
            isError = /"error"/.test(first);
        }
        if (isError) {
            reader.cancel().catch(() => {});
            return { refused: true, res };
        }
    }
    const body = new ReadableStream<Uint8Array>({
        start(c) {
            for (const ch of chunks) c.enqueue(ch);
        },
        async pull(c) {
            const { done, value } = await reader.read();
            if (done) c.close();
            else c.enqueue(value);
        },
        cancel(reason) {
            return reader.cancel(reason);
        },
    });
    return { refused: false, res: new Response(body, { status: res.status, statusText: res.statusText, headers: res.headers }) };
}

export function wrapFetchWithCacheControlFallback(baseFetch: typeof fetch): typeof fetch {
    return async (input, init) => {
        if (typeof init?.body !== 'string') return baseFetch(input, init);
        let bodyObj: Record<string, unknown>;
        try {
            bodyObj = JSON.parse(init.body);
        } catch {
            return baseFetch(input, init);
        }
        if (!bodyObj || typeof bodyObj !== 'object' || !Array.isArray(bodyObj.messages)) return baseFetch(input, init);
        const key = endpointKey(input, bodyObj.model);
        // GPT Chat caches prefixes automatically. Moving Anthropic's markers
        // from one tool call/result to the next rewrites the previous messages
        // even on relays that accept the field. Omit them from step one.
        const gptTools =
            Array.isArray(bodyObj.tools) && bodyObj.tools.length > 0 && typeof bodyObj.model === 'string' && /^(?:openai\/)?gpt-[0-9]/i.test(bodyObj.model);
        if (gptTools || refused.has(key)) {
            return stripCacheControl(bodyObj) ? baseFetch(input, { ...init, body: JSON.stringify(bodyObj) }) : baseFetch(input, init);
        }
        const res = await baseFetch(input, init);
        if (res.ok && init.body.includes('cache_control')) {
            // A relay that opened its stream before the upstream answered
            // (Magpie, keeping the connection alive) sends the upstream's 4xx
            // as the stream's first event, under a 200 (Discord: dalek).
            const peeked = await peekStreamError(res);
            if (!peeked.refused) return peeked.res;
            stripCacheControl(bodyObj);
            refused.add(key);
            return baseFetch(input, { ...init, body: JSON.stringify(bodyObj) });
        }
        if (res.ok || res.status < 400 || res.status >= 500) return res;
        const errText = await res
            .clone()
            .text()
            .catch(() => '');
        if (!/cache_control/i.test(errText) || !stripCacheControl(bodyObj)) return res;
        refused.add(key);
        return baseFetch(input, { ...init, body: JSON.stringify(bodyObj) });
    };
}

/** For tests: forget which endpoints refused the marker. */
export function resetCacheControlRefusals(): void {
    refused.clear();
}
