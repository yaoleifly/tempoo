// One thread-list fetch at a time (AppModel's bootstrap and refreshThreads).
// Port of App/ListFetches.swift.

package me.yetone.alma.app

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.support.PollBackoff

/** What a list fetch reads: bootstrap reads everything refreshThreads
 *  does, and the models, so it stands in for one. */
enum class ListFetch { Refresh, Bootstrap }

/**
 * A call while a fetch runs does not start another: it waits for it, and
 * one more run follows, the largest kind asked for meanwhile, so whatever
 * the running fetch was too early to see is still read once. Before this
 * every trigger fetched on its own: a foreground ran the bootstrap and, a
 * moment later, the socket's reconnect a refresh, and a link that kept
 * dropping fetched the list again on every reconnect (Discord: pseudoyu, the
 * relay serving the list hundreds of times a minute).
 * Not thread-safe: call it on one thread (AppModel's main scope).
 */
class ListFetches<K : Comparable<K>>(private val scope: CoroutineScope) {
    private var running: Job? = null
    private var pending: K? = null
    /** Runs that started (for tests and the log). */
    var runs = 0
        private set

    suspend fun run(kind: K, op: suspend (K) -> Unit) {
        running?.takeIf { it.isActive }?.let { job ->
            pending = pending?.let { maxOf(it, kind) } ?: kind
            job.join()
            return
        }
        val job = scope.launch {
            var next: K? = kind
            while (next != null) {
                runs += 1
                op(next)
                next = pending
                pending = null
            }
        }
        running = job
        job.join()
    }
}

/**
 * A fetch asked again on its own after it fails, sooner at first
 * (PollBackoff). One at a time, as the list's are, so an older answer never
 * lands on a newer one. Call it on one thread, as ListFetches.
 */
class RetriedFetch(private val scope: CoroutineScope, base: Long = 2_000L, cap: Long = 30_000L) {
    private val fetches = ListFetches<ListFetch>(scope)
    private val waits = PollBackoff(base, cap)
    private var retry: Job? = null

    /** [op] returns false to be asked again. */
    suspend fun run(op: suspend () -> Boolean) {
        fetches.run(ListFetch.Refresh) {
            if (op()) {
                stop()
                waits.reset()
            } else if (retry == null) {
                val wait = waits.next(changed = false)
                retry = scope.launch {
                    delay(wait)
                    retry = null
                    run(op)
                }
            }
        }
    }

    fun stop() {
        retry?.cancel()
        retry = null
    }
}
