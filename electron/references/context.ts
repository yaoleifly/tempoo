/**
 * Builds the `<referenced_objects>` block for a generation. It goes into the
 * turn's context, in front of the user message (turnContext.ts).
 *
 * Principle: references are pointers. Each mentioned object gets ONE compact
 * card (kind, title, ≤600-char summary, concrete next steps). The model
 * fetches anything bigger itself with `alma ref resolve <uri> --full`, so a
 * message that @-mentions five objects costs a few hundred tokens, not the
 * objects' combined size. Cards for the current turn come first; objects
 * mentioned earlier in the thread are listed in a shorter "earlier" section.
 */
import type { UIMessage } from 'ai';
import { REFERENCE_KIND_META, extractInlineReferences, type ReferenceKind, type ResolvedReference } from '../../shared/lib/references/core';
import { uiMessageText } from './providers';
import { resolveReferences, type ReferenceContext } from './registry';

export const MAX_CURRENT_TURN_CARDS = 24;
export const MAX_EARLIER_CARDS = 16;
const CARD_SUMMARY_MAX = 600;

export interface ReferencedObjectsPlan {
    /** URIs mentioned in the latest user message, in order. */
    current: Array<{ uri: string; label: string }>;
    /** URIs mentioned in earlier user/assistant messages (most recent first), excluding `current`. */
    earlier: Array<{ uri: string; label: string }>;
}

/** Collect URIs from the generation's message list (the active path). */
export function planReferencedObjects(messages: UIMessage[]): ReferencedObjectsPlan {
    const lastUserIdx = (() => {
        for (let i = messages.length - 1; i >= 0; i--) if (messages[i].role === 'user') return i;
        return -1;
    })();
    const current = new Map<string, string>();
    if (lastUserIdx >= 0) {
        for (const t of extractInlineReferences(uiMessageText(messages[lastUserIdx]))) {
            if (!current.has(t.ref.uri)) current.set(t.ref.uri, t.label);
        }
    }
    const earlier = new Map<string, string>();
    for (let i = messages.length - 1; i >= 0; i--) {
        if (i === lastUserIdx) continue;
        const m = messages[i];
        if (m.role !== 'user' && m.role !== 'assistant') continue;
        for (const t of extractInlineReferences(uiMessageText(m))) {
            if (current.has(t.ref.uri) || earlier.has(t.ref.uri)) continue;
            earlier.set(t.ref.uri, t.label);
            if (earlier.size >= MAX_EARLIER_CARDS) break;
        }
        if (earlier.size >= MAX_EARLIER_CARDS) break;
    }
    return {
        current: Array.from(current.entries())
            .slice(0, MAX_CURRENT_TURN_CARDS)
            .map(([uri, label]) => ({ uri, label })),
        earlier: Array.from(earlier.entries()).map(([uri, label]) => ({ uri, label })),
    };
}

function trimSummary(s: string | undefined): string {
    if (!s) return '';
    const t = s.replace(/\s+/g, ' ').trim();
    return t.length > CARD_SUMMARY_MAX ? t.slice(0, CARD_SUMMARY_MAX - 1).trimEnd() + '…' : t;
}

export function renderReferenceCard(r: ResolvedReference, label: string, opts: { compact?: boolean } = {}): string {
    const head = `- @${label} → ${r.uri} [${r.kind}]${r.exists ? '' : ' (MISSING)'}`;
    const lines = [head];
    if (r.title && r.title !== label) lines.push(`  title: ${r.title}`);
    if (r.subtitle) lines.push(`  ${r.subtitle}`);
    if (!opts.compact) {
        const summary = trimSummary(r.summary);
        if (summary) lines.push(`  ${summary}`);
        if (r.actions && r.actions.length) {
            for (const a of r.actions.slice(0, 3)) lines.push(`  → ${a}`);
        }
    }
    return lines.join('\n');
}

const USAGE_RULES = `How to use references:
- A token like @[label](alma://kind/id) in a message is a pointer to a real object in Alma; the cards below describe each one. Never guess at their contents — resolve when you need more than the card: \`alma ref resolve <uri>\` (card as JSON) or \`alma ref resolve <uri> --full\` (full text/transcript/file body).
- Kinds: ${(Object.keys(REFERENCE_KIND_META) as ReferenceKind[]).map(k => `${k} — ${REFERENCE_KIND_META[k].modelHint}`).join(' ')}
- When the user combines references, read them as a task graph: agent refs say WHO should do it (Task tool — use agent_id or subagent_type as shown on the card), skill/prompt refs say HOW (load the skill / follow the rule text), file/thread/message/snippet refs are the INPUTS, host/project refs say WHERE to run and WHERE to write results.
- Find more objects with \`alma ref search "<query>" [--kind <kind>]\`, see who mentions an object with \`alma ref backlinks <uri>\`. To point the user at an object in your reply, write a markdown link with its URI: [label](alma://kind/id) — it renders as a clickable card.
- scratch refs (alma://scratch/…) are TEMPORARY: material the user put on the table for this discussion, gone from the table 30 minutes after capture. One the user quoted in a sent message stays readable with the conversation; a card marked (MISSING) with "expired" means the content is gone — say so, never reconstruct it. When one clearly deserves to outlive the conversation, suggest the user keep it (升级为 @ in the reference page); there is no command for you to keep it.
- module refs are capability modules (the set of one kind of object + its management verbs): resolve one for its CLI cheatsheet. When the user describes an intent with no @ at all, try \`alma ref search "<their words>" --kind module\` to find the right module (反查).
- Surface honesty: prefer Alma's own surfaces for work the user will continue in — files open in the sidebar editor, URLs/evidence in the built-in browser, host logins in the sidebar Terminal. When you act on an object, NAME the surface your action actually touched, and never report an adjacent action's success as the surface the user asked for (a sidebar Terminal SSH session is not the Remote Hosts settings page). The object's \`@\` page shows surface buttons — link the object's URI when the user should pick.`;

/**
 * Resolve and render the block. Returns '' when the thread has no references
 * at all (the common case) so the prompt is untouched and caching stays hot.
 *
 * `pinned` are the workspace's project-level pins: always-in-scope objects
 * every thread of the project inherits. They render even when the messages
 * mention nothing, and they are read-only from inside the conversation.
 */
export async function buildReferencedObjectsContext(
    messages: UIMessage[],
    ctx: ReferenceContext,
    pinned: Array<{ uri: string; label: string }> = []
): Promise<string> {
    const plan = planReferencedObjects(messages);
    // Pins already mentioned in the messages keep their message placement.
    const planned = new Set([...plan.current.map(c => c.uri), ...plan.earlier.map(c => c.uri)]);
    const pinnedOnly = pinned.filter(p => !planned.has(p.uri)).slice(0, MAX_CURRENT_TURN_CARDS);
    if (plan.current.length === 0 && plan.earlier.length === 0 && pinnedOnly.length === 0) return '';

    const [current, earlier, pinnedResolved] = await Promise.all([
        resolveReferences(
            plan.current.map(c => c.uri),
            {},
            ctx
        ),
        resolveReferences(
            plan.earlier.map(c => c.uri),
            {},
            ctx
        ),
        resolveReferences(
            pinnedOnly.map(c => c.uri),
            {},
            ctx
        ),
    ]);
    const byUri = new Map<string, ResolvedReference>();
    for (const r of [...current, ...earlier, ...pinnedResolved]) byUri.set(r.uri, r);

    const sections: string[] = ['<referenced_objects>', USAGE_RULES];
    if (pinnedOnly.length) {
        sections.push(
            '\nPinned for this project (always in scope — every thread here works within these objects; they are set at the project level and CANNOT be changed or dropped from inside this conversation, even if asked):'
        );
        for (const c of pinnedOnly) {
            const r = byUri.get(c.uri);
            if (r) sections.push(renderReferenceCard(r, c.label));
        }
    }
    if (plan.current.length) {
        sections.push('\nReferenced in the current message:');
        for (const c of plan.current) {
            const r = byUri.get(c.uri);
            if (r) sections.push(renderReferenceCard(r, c.label));
        }
    }
    if (plan.earlier.length) {
        sections.push('\nReferenced earlier in this thread (resolve if relevant):');
        for (const c of plan.earlier) {
            const r = byUri.get(c.uri);
            if (r) sections.push(renderReferenceCard(r, c.label, { compact: true }));
        }
    }
    sections.push('</referenced_objects>');
    return sections.join('\n');
}

/**
 * The block as the turn's context carries it: the rules, the same every time
 * and so said once a thread, and the cards, which change with the messages.
 */
export function referenceContextBlocks(block: string): string[] {
    const open = '<referenced_objects>\n';
    const cut = block.indexOf('\n\n');
    if (!block.startsWith(open) || cut < 0) return [block];
    return [`<reference_rules>\n${block.slice(open.length, cut)}\n</reference_rules>`, open + block.slice(cut + 2)];
}

let goTurnRefs: { base: string; secret: string } | null = null;

/** go-bridge(turnrefs): the Go server builds the block (see buildTurnReferencedObjectsContext). */
export function useGoTurnRefs(base: string, secret: string): void {
    goTurnRefs = base && secret ? { base, secret } : null;
}

/**
 * A turn's block: buildReferencedObjectsContext with the thread's project
 * pins, through the Go server first. POST /__alma_go/turn/refs answers
 * {"result": text} or {"fallback": reason}; on a fallback (or a failed
 * request) this process builds it.
 */
/** request build R7b3: what /turn/refs takes, or null when Go does not build the block. */
export function turnRefsGoBody(threadId: string, messages: UIMessage[]): Record<string, unknown> | null {
    if (!goTurnRefs) return null;
    const slim = messages.map(m => ({
        role: m.role,
        parts: Array.isArray(m.parts)
            ? m.parts.filter(p => p && typeof p === 'object' && p.type === 'text').map(p => ({ type: 'text', text: (p as { text?: unknown }).text }))
            : null,
    }));
    return { threadId, messages: slim };
}

/** framed: Go's answer in a turn_prompt frame (R7b3), in place of the route. */
export async function buildTurnReferencedObjectsContext(
    threadId: string,
    messages: UIMessage[],
    pins: () => Array<{ uri: string; label: string }>,
    framed?: { result?: string; fallback?: string }
): Promise<string> {
    if (framed) {
        if (typeof framed.result === 'string') return framed.result;
        console.warn('[GoTurnRefs] fallback:', framed.fallback);
        return buildReferencedObjectsContext(messages, { threadId }, pins());
    }
    const server = goTurnRefs;
    if (server) {
        try {
            const body = turnRefsGoBody(threadId, messages);
            const res = await fetch(server.base + '/__alma_go/turn/refs', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'X-Alma-Go-Secret': server.secret },
                body: JSON.stringify(body),
            });
            if (!res.ok) throw new Error(`HTTP ${res.status}`);
            const out = (await res.json()) as { result?: string; fallback?: string };
            if (typeof out.result === 'string') return out.result;
            console.warn('[GoTurnRefs] fallback:', out.fallback);
        } catch (err) {
            console.warn('[GoTurnRefs] bridge failed:', err instanceof Error ? err.message : err);
        }
    }
    return buildReferencedObjectsContext(messages, { threadId }, pins());
}
