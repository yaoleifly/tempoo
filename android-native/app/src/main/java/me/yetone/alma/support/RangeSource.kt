// A release asset read by byte range, over a connection for each lane. A
// CDN that holds every connection to a slow rate (GitHub's, seen from China:
// 150 KB/s) holds each of them on its own, so the lanes add up; they are
// HTTP/1.1, as HTTP/2 would put them all on one connection again
// (postmortem 669).
//
// Free of Android so it runs under unit tests.

package me.yetone.alma.support

import java.io.IOException
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.Socket
import java.util.concurrent.CancellationException
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import javax.net.SocketFactory
import okhttp3.ConnectionPool
import okhttp3.OkHttpClient
import okhttp3.Protocol
import okhttp3.Request

/** [url] through the address it redirects to, asked again when that expires. */
internal class RangeSource(
    private val url: String,
    knownSize: Long?,
    private val agent: String,
    override val lanes: Int = LANES,
    private val patienceMs: Long = PATIENCE_MS,
    private val alive: () -> Boolean = { true },
    /** Whether nobody waits for this download: its lanes then ask for little at a time. Read for every range. */
    private val quiet: () -> Boolean = { false },
    /** Whether the line is wanted for something else right now. */
    private val aside: () -> Boolean = { false },
) : DeltaApk.Source {
    private val fast = OkHttpClient.Builder()
        .connectTimeout(10, TimeUnit.SECONDS).readTimeout(STALL_SECONDS, TimeUnit.SECONDS)
        .protocols(listOf(Protocol.HTTP_1_1))
        .connectionPool(ConnectionPool(lanes, 30, TimeUnit.SECONDS))
        .followRedirects(false).followSslRedirects(false).build()
    /** Its own connections: how much may be under way is settled when one opens. */
    private val slim = fast.newBuilder().socketFactory(Narrow(QUIET_WINDOW)).build()
    private val client get() = if (quiet()) slim else fast

    private val halt = CountDownLatch(1)
    @Volatile private var target: String = insist { resolve() }
    override val size: Long = knownSize ?: insist { probeSize() }

    private fun resolve(): String {
        var u = url
        repeat(5) {
            val req = Request.Builder().url(u).head().header("User-Agent", agent).build()
            client.newCall(req).execute().use { r ->
                val loc = r.header("Location")
                if (r.isRedirect && loc != null) u = r.request.url.resolve(loc)?.toString() ?: return u else return u
            }
        }
        return u
    }

    /** A new address after [used] stopped answering; the lanes that find it replaced already take that one. */
    @Synchronized private fun renew(used: String) {
        if (target == used) target = resolve()
    }

    private fun probeSize(): Long {
        val req = Request.Builder().url(target).header("Range", "bytes=0-0").header("User-Agent", agent).build()
        return client.newCall(req).execute().use { r ->
            r.header("Content-Range")?.substringAfterLast('/')?.toLongOrNull()?.takeIf { r.code == 206 && it > 0 }
        } ?: throw Refused("no size")
    }

    /** Goes on from the byte it got to when the connection breaks. */
    override fun read(offset: Long, length: Long, sink: (ByteArray, Int, Int) -> Unit) {
        val buf = ByteArray(64 * 1024)
        var got = 0L
        var from = target
        insist({ got }, { runCatching { renew(from) } }) {
            while (got < length) {
                from = target
                val slow = quiet()
                val req = Request.Builder().url(from).header("User-Agent", agent)
                    .header("Range", "bytes=${offset + got}-${offset + length - 1}").build()
                (if (slow) slim else fast).newCall(req).execute().use { r ->
                    if (r.code != 206) throw Refused("no range: HTTP ${r.code}")
                    val body = r.body!!.byteStream()
                    // Once somebody waits for it, the rest comes over a connection that asks for more at a time.
                    while (got < length && (!slow || quiet())) {
                        val n = body.read(buf, 0, minOf(length - got, buf.size.toLong()).toInt())
                        if (n < 0) throw IOException("range ended early")
                        sink(buf, 0, n)
                        got += n
                        // Not reading closes the window, and the server stops sending.
                        while (aside() && alive() && !halt.await(ASIDE_MS, TimeUnit.MILLISECONDS)) Unit
                    }
                }
            }
        }
    }

    /**
     * [once] until it comes through: a phone changes networks and rides lifts. [patienceMs] without [got] going up
     * give up as [Unreachable]; a server that answers no is asked [TRIES] times, with [refused] in between.
     */
    private fun <T> insist(got: () -> Long = { 0L }, refused: () -> Unit = {}, once: () -> T): T {
        var had = got()
        var noes = 0
        var pause = PAUSE_MS
        var heard = System.nanoTime()
        while (true) {
            if (halt.count == 0L) throw IOException("stopped")
            if (!alive()) throw CancellationException("update called off")
            val failure = try { return once() } catch (e: IOException) { e }
            if (halt.count == 0L) throw failure
            if (got() > had) { had = got(); heard = System.nanoTime(); noes = 0; pause = PAUSE_MS }
            if (failure is Refused) {
                if (++noes >= TRIES) throw failure
                refused()
            } else if (System.nanoTime() - heard > patienceMs * 1_000_000) {
                throw Unreachable(failure)
            }
            halt.await(pause, TimeUnit.MILLISECONDS)
            pause = minOf(pause * 2, PAUSE_MAX_MS)
        }
    }

    override fun stop() {
        halt.countDown()
        fast.dispatcher.cancelAll() // both clients'
    }

    /** Lets the lanes' connections go. */
    fun close() {
        fast.connectionPool.evictAll()
    }

    /** The server's answer was no: asking it more often doesn't change that. */
    private class Refused(message: String) : IOException(message)

    /** The network was away for longer than anyone wants to wait. */
    class Unreachable(cause: IOException) : IOException(cause.message, cause)

    companion object {
        const val LANES = 12
        const val TRIES = 4
        /** Of each lane, on its way at most: a phone's own 1 MB each would hold up a page that opens by seconds. */
        const val QUIET_WINDOW = 16 * 1024
        private const val PATIENCE_MS = 30_000L
        private const val STALL_SECONDS = 15L
        private const val PAUSE_MS = 300L
        private const val ASIDE_MS = 50L
        private const val PAUSE_MAX_MS = 3_000L
    }
}

/** Sockets the other side may have [window] bytes under way to at most. */
internal class Narrow(private val window: Int) : SocketFactory() {
    override fun createSocket() = Socket().apply { receiveBufferSize = window }
    override fun createSocket(host: String, port: Int): Socket = createSocket().apply { connect(InetSocketAddress(host, port)) }
    override fun createSocket(host: InetAddress, port: Int): Socket = createSocket().apply { connect(InetSocketAddress(host, port)) }
    override fun createSocket(host: String, port: Int, from: InetAddress, fromPort: Int): Socket =
        createSocket().apply { bind(InetSocketAddress(from, fromPort)); connect(InetSocketAddress(host, port)) }
    override fun createSocket(host: InetAddress, port: Int, from: InetAddress, fromPort: Int): Socket =
        createSocket().apply { bind(InetSocketAddress(from, fromPort)); connect(InetSocketAddress(host, port)) }
}
