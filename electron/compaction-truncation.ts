/**
 * Telling a truncation from a summary.
 *
 * When the summary model fails, compaction falls back to dropping the older
 * messages without an AI summary (fallbackCompaction, the mid-turn
 * deterministic fallback, and their Go mirrors in server-go/internal/turns).
 * The divider used to say "N earlier messages were summarized" either way,
 * so a thread that had lost its earlier turns looked like a smooth
 * compaction (X: @Xezn_w). These helpers let the indicator say what
 * actually happened.
 */

/** fallbackCompaction's notice row id prefix (Node and server-go). */
const TRUNCATION_NOTICE_ID_PREFIX = 'truncation-notice-';

/** The summaries the deterministic fallbacks write (context-compactor.ts, compaction_format.go). */
const TRUNCATION_SUMMARY_MARKERS = ['were removed without an AI summary', 'Automatic AI summarization failed'];

export function isTruncationSummary(summary: string | null | undefined): boolean {
    return !!summary && TRUNCATION_SUMMARY_MARKERS.some(m => summary.includes(m));
}

/** Whether a compaction result dropped messages without an AI summary. */
export function isTruncationResult(result: { summary?: string | null; compactedMessages?: ReadonlyArray<{ id?: string }> }): boolean {
    const first = result.compactedMessages?.[0]?.id;
    return (typeof first === 'string' && first.startsWith(TRUNCATION_NOTICE_ID_PREFIX)) || isTruncationSummary(result.summary);
}

/** The divider's text (the model never sees it: compaction-view.ts drops it). */
export function compactionIndicatorText(count: number, originalTokens: number, compactedTokens: number, truncated: boolean): string {
    const what = truncated
        ? `${count} earlier messages were removed without an AI summary to save context space.`
        : `${count} earlier messages were summarized to save context space.`;
    return `---\n\n🗜️ **Context Compacted**\n\n${what}\nTokens: ${originalTokens.toLocaleString()} → ${compactedTokens.toLocaleString()} (saved ~${(originalTokens - compactedTokens).toLocaleString()})\n\n---`;
}
