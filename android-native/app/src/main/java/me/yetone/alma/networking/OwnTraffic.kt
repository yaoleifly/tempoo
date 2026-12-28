// The app's own requests to the computer, as long as they are out. An update
// downloads over a dozen connections; a chat opened meanwhile would get what
// they leave of the line, so a download nobody waits for stands aside while
// one of these is out (postmortem 672).

package me.yetone.alma.networking

import java.util.concurrent.ConcurrentHashMap

object OwnTraffic {
    /** One out for longer is waiting for the computer, not for the line. A first list of thousands of chats takes 12 s of a slow one. */
    private const val LONG_MS = 30_000L
    /** Opening a page asks for one thing after another. */
    private const val REST_MS = 250L

    private val out = ConcurrentHashMap<Any, Long>()
    @Volatile private var lastEnd = Long.MIN_VALUE / 2

    suspend fun <T> on(request: suspend () -> T): T {
        val key = Any()
        out[key] = now()
        try {
            return request()
        } finally {
            out.remove(key)
            lastEnd = now()
        }
    }

    /** A piece of an answer that comes bit by bit. */
    fun heard() {
        lastEnd = now()
    }

    fun busy(): Boolean {
        val now = now()
        return now - lastEnd < REST_MS || out.values.any { now - it < LONG_MS }
    }

    private fun now() = System.nanoTime() / 1_000_000
}
