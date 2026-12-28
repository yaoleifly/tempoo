/**
 * The prompt an image model draws from: the user's own words in their last
 * message. The chat view puts notes for the chat model before them — the
 * "[Message sent-at: …]" line on every user message and the "[This message
 * arrived while you were busy …]" note (compaction-view.ts pushRow) — and
 * joining every text part sent those to gpt-image and the rest as part of
 * what to draw. A reply's quoted context stays: "make this one bigger" needs it.
 */
const MODEL_NOTE = /^\[(?:Message sent-at:|This message arrived while you were busy)/;

/** Whether a user message's text part is one of those notes, not the user's words. */
export function isModelNote(text: string): boolean {
    return MODEL_NOTE.test(text.trimStart());
}

export function imagePromptOf(parts: ReadonlyArray<{ type: string; text?: unknown }> | undefined): string {
    return (parts ?? [])
        .filter((p): p is { type: 'text'; text: string } => p.type === 'text' && typeof p.text === 'string')
        .map(p => p.text)
        .filter(text => !isModelNote(text))
        .join('\n')
        .trim();
}
