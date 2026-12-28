package me.yetone.alma.support

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.async

/**
 * One fetch for everybody who asks for the same thing while it is on its way.
 * It runs in [scope], so it goes on when the one who asked first has left.
 */
class SharedFetch<T>(private val scope: CoroutineScope) {
    private val underway = HashMap<String, Deferred<T>>()

    suspend fun of(key: String, load: suspend () -> T): T {
        val fetch = synchronized(underway) {
            underway[key] ?: scope.async { load() }.also { d ->
                underway[key] = d
                d.invokeOnCompletion { synchronized(underway) { if (underway[key] === d) underway.remove(key) } }
            }
        }
        return fetch.await()
    }
}
