package me.yetone.alma.relay

import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.selects.select
import kotlinx.coroutines.withTimeoutOrNull

/** What the app came back to, see [ResumeRace.run]. */
sealed interface ResumeOutcome<out T> {
    /** The old link answered: nothing changes. */
    data object Alive : ResumeOutcome<Nothing>

    /** A new link was ready before the old one answered. */
    data class Fresh<T>(val link: T) : ResumeOutcome<T>

    /** The old link is dead. A dial that began is still on its way. */
    data class Dead(val why: String) : ResumeOutcome<Nothing>
}

/**
 * The app is back on screen and its relay link may be long dead: a sleeping
 * phone's socket ends without a word. Proving that takes seconds of silence,
 * and only then did a new dial start, so every return to the app cost the
 * whole wait plus the whole dial (X: ZhiLinBu). Here the new dial starts
 * beside the check, and whichever is ready first is the tunnel.
 * Mirrors `ResumeRace.swift`.
 */
@OptIn(ExperimentalCoroutinesApi::class)
object ResumeRace {
    /** A living link answers well within this, and no dial is started. */
    const val HEAD_START = 1_500L

    /** Away for longer than this, the old link is more likely dead than
     *  not: the dial starts at once. */
    const val LONG_AWAY = 30_000L

    fun headStart(awayMs: Long): Long = if (awayMs >= LONG_AWAY) 0 else HEAD_START

    /**
     * [prove] answers null when the old link is alive, else why it is dead.
     * [dial] starts a new link in the caller's own scope; it is the caller's
     * to use or to give up, also after this returned.
     */
    suspend fun <T : Any> run(
        headStartMs: Long,
        prove: suspend () -> String?,
        dial: () -> Deferred<T>,
    ): ResumeOutcome<T> = coroutineScope {
        val proof = async(start = CoroutineStart.UNDISPATCHED) { prove().let { if (it == null) ResumeOutcome.Alive else ResumeOutcome.Dead(it) } }
        try {
            val early = if (proof.isCompleted) proof.await() else withTimeoutOrNull(headStartMs) { proof.await() }
            if (early != null) return@coroutineScope early
            val started = dial()
            // Null: the old link settled it, or the dial failed and the old
            // link is all there is left to wait for.
            val link = select<T?> {
                proof.onAwait { null }
                started.onJoin { up(started) }
            }
            if (link != null) ResumeOutcome.Fresh(link) else proof.await()
        } finally {
            proof.cancel()
        }
    }

    /** The dial's link when it is up. */
    fun <T : Any> up(dial: Deferred<T>): T? =
        if (dial.isCompleted && dial.getCompletionExceptionOrNull() == null) dial.getCompleted() else null
}
