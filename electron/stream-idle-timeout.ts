/**
 * The stream watchdog's automatic idle limit (Settings → Network → "Stream
 * idle timeout" at 0): how long a turn's stream may go without a chunk
 * outside a tool call. 4× the base, 5× for a cron job (heavy unattended
 * work).
 *
 * It used to be 1× for a model Alma did not know to think, 3× for an image
 * model and 4× for a reasoning model or an ACP agent. Whether a model
 * thinks is a guess from its id, and a gateway's or a relay's own names are
 * in no catalog; one that queued a request, thought without sending its
 * thoughts, or built a long tool call before sending it was cut off at 60 s
 * and asked again, and each new try was cut off too: a Bot that never
 * said a word (X: @Fghvayxs; before that Discord: oneideals, for ACP).
 * What a short limit caught sooner, a connection that died, mostly shows
 * otherwise: an error, or keepalives that stop (the chatty transport limit,
 * still 1×).
 */
export function autoStreamIdleTimeoutMs(baseMs: number, turn: { cron: boolean }): number {
    return baseMs * (turn.cron ? 5 : 4);
}
