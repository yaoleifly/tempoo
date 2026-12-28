/**
 * Leave out the optional fields an OpenAI-style endpoint refuses.
 *
 * Alma adds fields to a request that nobody asked it for (prompt_cache_key,
 * tool_choice "auto", store, …), and a gateway may refuse the whole message
 * over one of them. LiteLLM checks every field against the backend it routes
 * to: 400 "anthropic does not support parameters: ['prompt_cache_key'], for
 * model=…" (X: @rawfruitsugar), so no message ever got through.
 *
 * So a 4xx that says such a field is not supported gets the request again
 * without it, and that endpoint and model are sent it no more (until the
 * server restarts). Only fields the model answers just as well without are
 * dropped, and only when the answer calls the field itself unsupported: a
 * refused *value* is the user's to see. What a user's own Extra Body adds
 * goes in further down and is never taken out.
 *
 * Mirrors server-go/internal/turns/refusedparams.go.
 */

import { thinkingOffFields } from './thinking-off';

const MAX_RETRIES = 4;

/** The fields Alma adds on its own that a reply does not need. */
const DROPPABLE = new Set([
    'prompt_cache_key',
    'prompt_cache_retention',
    'safety_identifier',
    'store',
    'include',
    'tool_choice',
    'parallel_tool_calls',
    'reasoning_effort',
    'reasoning',
    'reasoning.effort',
    'reasoning.summary',
    'verbosity',
    'text.verbosity',
    'thinking',
    'enable_thinking',
]);

/**
 * What thinking-off.ts sends for Off. A model that cannot stop thinking refuses
 * the switch in words of its own ("only supports thinking mode"), so an error
 * that speaks of thinking is enough: it thinks, as it did when Off sent
 * nothing, and the message gets through.
 */
const THINKING_OFF_PARAMS = ['thinking', 'enable_thinking', 'reasoning.effort=none'];
const REFUSED_OFF_RE = /think|reasoning|effort|\bnone\b/i;

/** LiteLLM: does not support parameters: ['a', 'b'] (a dict in old versions). */
const LIST_RE = /not support param(?:eter)?s?:?\s*[[{]([^\]}]*)[\]}]/gi;
const WORD_RE = /[a-z_]+(?:\.[a-z_]+)*/g;
const NAME_RE = new RegExp(
    // OpenAI: Unsupported parameter: 'a' …; Unknown parameter: 'a'.;
    // Unrecognized request argument supplied: a. Gemini: Unknown name "a".
    // Go and Rust servers: unknown field "a". Python: unexpected keyword argument 'a'.
    '(?:unsupported|unknown|unrecognized|unexpected)(?: request| keyword)? (?:parameter|param|argument|field|name|property)(?:s|\\(s\\))?(?: supplied)?\\s*:?\\s*[\\\\"\'`]*([a-z_]+(?:\\.[a-z_]+)*)' +
        // Groq: property 'a' is unsupported. Others: "a" is not supported.
        '|["\'`]([a-z_]+(?:\\.[a-z_]+)*)[\\\\"\'`]+ (?:is|are) (?:not supported|unsupported|not permitted|not allowed)',
    'gi'
);
/** pydantic: {"type":"extra_forbidden","loc":["body","a"],…}; a: Extra inputs are not permitted. */
const EXTRA_RE = /extra_forbidden|extra inputs are not permitted/i;
const LOC_RE = /"body\\*"\s*,\s*\\*"([a-z_]+)\\*"\s*\]|([a-z_]+(?:\.[a-z_]+)*)\s*(?::|—|-)\s*extra inputs/gi;

/** The fields an error text calls unsupported, of those Alma can do without. */
export function unsupportedParams(text: string): string[] {
    const out = new Set<string>();
    const add = (...names: (string | undefined)[]) => {
        for (const n of names) {
            const name = n?.toLowerCase();
            if (name && DROPPABLE.has(name)) out.add(name);
        }
    };
    for (const m of text.matchAll(LIST_RE)) add(...(m[1].match(WORD_RE) ?? []));
    for (const m of text.matchAll(NAME_RE)) add(m[1], m[2]);
    if (EXTRA_RE.test(text)) for (const m of text.matchAll(LOC_RE)) add(m[1], m[2]);
    return [...out];
}

/**
 * Takes the named fields out of a request body; the names that were in it.
 * A tool_choice that asks for more than "auto" (which is what leaving it out
 * means) stays, and so does a thinking switch that is not off. `a.b=v` names
 * the field only while it is v.
 */
function dropParams(body: Record<string, unknown>, names: readonly string[]): string[] {
    const dropped: string[] = [];
    for (const n of names) {
        const [path, only] = n.split('=');
        let at = body;
        let field = path;
        const dot = path.indexOf('.');
        if (dot > 0) {
            const parent = body[path.slice(0, dot)];
            if (!parent || typeof parent !== 'object' || Array.isArray(parent)) continue;
            at = parent as Record<string, unknown>;
            field = path.slice(dot + 1);
        } else if (n === 'reasoning_effort' && !(n in body)) {
            field = 'reasoning'; // the Responses API's name for it
        }
        if (!(field in at) || (field === 'tool_choice' && at[field] !== 'auto') || !thinkingSwitchOff(field, at[field])) continue;
        if (only !== undefined && at[field] !== only) continue;
        delete at[field];
        if (dot > 0 && !Object.keys(at).length) delete body[path.slice(0, dot)];
        dropped.push(n);
    }
    return dropped;
}

/** A thinking switch goes only when it says off; one that turns thinking on is what the user picked. Other fields always pass. */
function thinkingSwitchOff(field: string, value: unknown): boolean {
    if (field === 'thinking') return !!value && typeof value === 'object' && (value as { type?: unknown }).type === 'disabled';
    if (field === 'enable_thinking') return value === false;
    return true;
}

const refused = new Map<string, string[]>();

export function wrapFetchWithRefusedParams(modelId: string, baseFetch: typeof fetch): typeof fetch {
    return async (input, init) => {
        if (typeof init?.body !== 'string') return baseFetch(input, init);
        let body: Record<string, unknown>;
        try {
            body = JSON.parse(init.body);
        } catch {
            return baseFetch(input, init);
        }
        if (!body || typeof body !== 'object' || Array.isArray(body)) return baseFetch(input, init);
        const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
        const key = `${url}\u0000${modelId}`;
        if (dropParams(body, refused.get(key) ?? []).length) init = { ...init, body: JSON.stringify(body) };
        // An API that names one field at a time is asked again per field.
        for (let tries = 0; ; tries++) {
            const res = await baseFetch(input, init);
            if ((res.status !== 400 && res.status !== 422) || tries === MAX_RETRIES) return res;
            const text = await res
                .clone()
                .text()
                .catch(() => '');
            let dropped = dropParams(body, unsupportedParams(text));
            if (!dropped.length && REFUSED_OFF_RE.test(text) && thinkingOffFields(modelId)) dropped = dropParams(body, THINKING_OFF_PARAMS);
            if (!dropped.length) return res;
            console.log(`[RefusedParams] ${new URL(url).host} does not take ${dropped.join(', ')} for ${modelId}: sent again without`);
            refused.set(key, [...(refused.get(key) ?? []), ...dropped]);
            init = { ...init, body: JSON.stringify(body) };
        }
    };
}

/** For tests: forget which endpoints refused what. */
export function resetRefusedParams(): void {
    refused.clear();
}
