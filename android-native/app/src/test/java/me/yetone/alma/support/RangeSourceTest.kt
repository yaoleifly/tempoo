package me.yetone.alma.support

import java.io.BufferedOutputStream
import java.io.File
import java.io.IOException
import java.io.RandomAccessFile
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.util.concurrent.CancellationException
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong
import java.util.zip.CRC32
import java.util.zip.ZipEntry
import java.util.zip.ZipOutputStream
import kotlin.concurrent.thread
import kotlin.random.Random
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

/** The update over connections that are slow, break, or go to an address that expires. */
class RangeSourceTest {
    @get:Rule val tmp = TemporaryFolder()

    /** Serves [file] by range at `/signed/<n>`, where `/apk` redirects to; each connection has its own [rate]. */
    internal class Cdn(private val file: File, private val rate: Long = 0, private val delayMs: Long = 0) : AutoCloseable {
        private val socket = ServerSocket(0, 64, InetAddress.getByName("127.0.0.1"))
        val url get() = "http://127.0.0.1:${socket.localPort}/apk"
        val connections = AtomicInteger()
        val requests = AtomicInteger()
        val sent = AtomicLong()
        val resolved = AtomicInteger()
        /** Every so many range requests the connection breaks half way. */
        @Volatile var breakEvery = 0
        /** Only the newest signed address answers. */
        @Volatile var expireAfter = Int.MAX_VALUE
        /** Answers nothing by range. */
        @Volatile var noRanges = false
        /** The network is away: what is open breaks, what is new is hung up on. */
        @Volatile var away = false

        init {
            thread(isDaemon = true) {
                while (true) {
                    val s = try { socket.accept() } catch (_: IOException) { break }
                    if (away) { s.close(); continue }
                    connections.incrementAndGet()
                    thread(isDaemon = true) { runCatching { s.use { serve(it) } } }
                }
            }
        }

        private fun serve(s: Socket) {
            val input = s.getInputStream().bufferedReader(Charsets.ISO_8859_1)
            val out = BufferedOutputStream(s.getOutputStream(), 16 * 1024)
            fun say(head: String) { out.write((head + "\r\n\r\n").toByteArray()); out.flush() }
            while (true) {
                val line = input.readLine() ?: return
                var range: String? = null
                while (true) {
                    val h = input.readLine() ?: return
                    if (h.isEmpty()) break
                    if (h.startsWith("Range: bytes=")) range = h.removePrefix("Range: bytes=")
                }
                if (delayMs > 0) Thread.sleep(delayMs)
                val path = line.split(' ')[1]
                if (path == "/apk") {
                    say("HTTP/1.1 302 Found\r\nLocation: /signed/${resolved.incrementAndGet()}\r\nContent-Length: 0"); continue
                }
                if (line.startsWith("HEAD")) { say("HTTP/1.1 200 OK\r\nContent-Length: ${file.length()}"); continue }
                val nth = requests.incrementAndGet()
                val stale = path.substringAfterLast('/').toInt() < resolved.get() || nth == expireAfter
                if (stale || noRanges) { say("HTTP/1.1 ${if (stale) 403 else 500} No\r\nContent-Length: 0"); continue }
                val (from, to) = range!!.split('-').map { it.toLong() }
                val length = to - from + 1
                say("HTTP/1.1 206 Partial Content\r\nContent-Range: bytes $from-$to/${file.length()}\r\nContent-Length: $length")
                val broken = breakEvery > 0 && nth % breakEvery == 0
                val began = System.nanoTime()
                RandomAccessFile(file, "r").use { r ->
                    r.seek(from)
                    val buf = ByteArray(16 * 1024)
                    var left = length
                    while (left > 0) {
                        if (away || broken && left <= length / 2) { out.flush(); return }
                        val n = r.read(buf, 0, minOf(left, buf.size.toLong()).toInt())
                        out.write(buf, 0, n); left -= n; sent.addAndGet(n.toLong())
                        if (rate > 0) {
                            out.flush()
                            val due = (length - left) * 1000 / rate - (System.nanoTime() - began) / 1_000_000
                            if (due > 0) Thread.sleep(due)
                        }
                    }
                }
                out.flush()
            }
        }

        override fun close() = socket.close()
    }

    private fun random(seed: Long, n: Int) = ByteArray(n).also { Random(seed).nextBytes(it) }

    private fun zip(f: File, entries: List<Pair<String, ByteArray>>) {
        ZipOutputStream(f.outputStream()).use { z ->
            for ((name, data) in entries) {
                val e = ZipEntry(name).apply {
                    method = ZipEntry.STORED; size = data.size.toLong(); compressedSize = size
                    crc = CRC32().also { it.update(data) }.value
                }
                z.putNextEntry(e); z.write(data); z.closeEntry()
            }
        }
    }

    /** An installed APK and a newer one: 4 MB new, 2 MB the same, spread over [n] places. */
    private fun apks(n: Int = 8): Pair<File, File> {
        val old = tmp.newFile("old.apk"); val new = tmp.newFile("new.apk")
        val same = List(n) { "lib/$it.so" to random(it.toLong(), 2_000_000 / n) }
        zip(old, same + ("classes.dex" to random(100, 3_000_000)))
        zip(new, same.flatMapIndexed { i, e -> listOf(e, "res/$i.png" to random(200L + i, 1_000_000 / n)) } + ("classes.dex" to random(101, 3_000_000)))
        return old to new
    }

    @Test fun lanesHaveConnectionsOfTheirOwn() {
        val (old, new) = apks()
        // 400 KB/s a connection: 4 MB take 10 s over one.
        Cdn(new, rate = 400_000).use { cdn ->
            val out = tmp.newFile("out.apk")
            val source = RangeSource(cdn.url, new.length(), "test")
            val began = System.nanoTime()
            val seen = AtomicLong()
            val plan = DeltaApk.build(old, source, out) { done, _ -> seen.accumulateAndGet(done, ::maxOf) }
            source.close()
            val ms = (System.nanoTime() - began) / 1_000_000
            assertArrayEquals(new.readBytes(), out.readBytes())
            assertTrue("${cdn.connections.get()} connections", cdn.connections.get() in 6..RangeSource.LANES + 1)
            assertTrue("$ms ms", ms < 6_000)
            // Nothing travels twice, the end of the file least of all.
            assertTrue("sent ${cdn.sent.get()} of ${plan.downloadBytes}", cdn.sent.get() < plan.downloadBytes + 70_000)
        }
    }

    @Test fun aBrokenConnectionGoesOnFromWhereItGotTo() {
        val (old, new) = apks()
        Cdn(new).use { cdn ->
            cdn.breakEvery = 3
            val out = tmp.newFile("out.apk")
            val plan = DeltaApk.build(old, RangeSource(cdn.url, new.length(), "test"), out)
            assertArrayEquals(new.readBytes(), out.readBytes())
            assertTrue("sent ${cdn.sent.get()} of ${plan.downloadBytes}", cdn.sent.get() < plan.downloadBytes + 400_000)
        }
    }

    @Test fun anExpiredAddressIsAskedForOnce() {
        val (old, new) = apks()
        Cdn(new).use { cdn ->
            cdn.expireAfter = 5
            val out = tmp.newFile("out.apk")
            DeltaApk.build(old, RangeSource(cdn.url, null, "test"), out)
            assertArrayEquals(new.readBytes(), out.readBytes())
            assertTrue("${cdn.resolved.get()} addresses", cdn.resolved.get() in 2..4)
        }
    }

    @Test fun aServerWithoutRangesFailsSoonAndLeavesTheFile() {
        val (old, new) = apks()
        Cdn(new).use { cdn ->
            cdn.noRanges = true
            val began = System.nanoTime()
            try {
                DeltaApk.build(old, RangeSource(cdn.url, new.length(), "test"), tmp.newFile("out.apk"))
                fail("built")
            } catch (e: IOException) {
                assertTrue(e.message, e.message!!.contains("no range"))
            }
            assertTrue((System.nanoTime() - began) / 1_000_000 < 5_000)
            assertEquals(0, Thread.getAllStackTraces().keys.count { it.name.startsWith("update-") })
        }
    }

    /** While the app asks its computer for something, the lanes read nothing; then they go on where they were. */
    @Test fun theLanesStandAsideAndGoOn() {
        val (old, new) = apks()
        Cdn(new, rate = 200_000).use { cdn ->
            val aside = AtomicBoolean()
            val seen = AtomicLong()
            val still = mutableListOf<Long>()
            val away = thread {
                Thread.sleep(500); aside.set(true)
                Thread.sleep(300); still += seen.get()
                Thread.sleep(1_200); still += seen.get()
                aside.set(false)
            }
            val out = tmp.newFile("out.apk")
            val source = RangeSource(cdn.url, new.length(), "test", quiet = { true }, aside = aside::get)
            DeltaApk.build(old, source, out) { done, _ -> seen.accumulateAndGet(done, ::maxOf) }
            source.close(); away.join()
            assertArrayEquals(new.readBytes(), out.readBytes())
            assertTrue("nothing had come before", still[0] > 0)
            assertEquals("came while standing aside", still[0], still[1])
        }
    }

    /** An abandoned download ends even while it stands aside. */
    @Test fun standingAsideEndsWithTheDownload() {
        val (old, new) = apks()
        Cdn(new).use { cdn ->
            val alive = AtomicBoolean(true)
            thread { Thread.sleep(600); alive.set(false) }
            val began = System.nanoTime()
            try {
                DeltaApk.build(old, RangeSource(cdn.url, new.length(), "test", alive = alive::get, aside = { true }), tmp.newFile("out.apk"))
                fail("built")
            } catch (_: CancellationException) {
            }
            assertTrue((System.nanoTime() - began) / 1_000_000 < 3_000)
        }
    }

    /** Somebody taps the update while it downloads by itself: what is left comes over connections of the system's size. */
    @Test fun aTapOnTheWayOpensTheLanesUp() {
        val (old, new) = apks()
        Cdn(new, rate = 200_000).use { cdn ->
            val quiet = AtomicBoolean(true)
            var before = 0
            thread { Thread.sleep(500); before = cdn.connections.get(); quiet.set(false) }
            val out = tmp.newFile("out.apk")
            val source = RangeSource(cdn.url, new.length(), "test", quiet = quiet::get)
            DeltaApk.build(old, source, out)
            source.close()
            assertArrayEquals(new.readBytes(), out.readBytes())
            assertTrue("$before connections, then ${cdn.connections.get()}", before in 1..<cdn.connections.get())
        }
    }

    @Test fun aNarrowSocketAsksForLittleAtATime() {
        assertTrue(Narrow(16 * 1024).createSocket().use { it.receiveBufferSize } in 8 * 1024..64 * 1024)
    }

    @Test fun aNetworkAwayForSecondsIsWaitedFor() {
        val (old, new) = apks()
        Cdn(new, rate = 200_000).use { cdn ->
            thread { Thread.sleep(400); cdn.away = true; Thread.sleep(3_000); cdn.away = false }
            val out = tmp.newFile("out.apk")
            val plan = DeltaApk.build(old, RangeSource(cdn.url, new.length(), "test"), out)
            assertFalse(cdn.away)
            assertArrayEquals(new.readBytes(), out.readBytes())
            assertTrue("sent ${cdn.sent.get()} of ${plan.downloadBytes}", cdn.sent.get() < plan.downloadBytes + 800_000)
        }
    }

    /** Before there is an address to download from. */
    @Test fun aNetworkAwayAtTheStartIsWaitedFor() {
        val (old, new) = apks()
        Cdn(new).use { cdn ->
            cdn.away = true
            thread { Thread.sleep(1_500); cdn.away = false }
            val out = tmp.newFile("out.apk")
            DeltaApk.build(old, RangeSource(cdn.url, null, "test"), out)
            assertArrayEquals(new.readBytes(), out.readBytes())
        }
    }

    @Test fun aNetworkGoneForGoodIsSaidSo() {
        val (old, new) = apks()
        Cdn(new, rate = 200_000).use { cdn ->
            thread { Thread.sleep(400); cdn.away = true }
            try {
                DeltaApk.build(old, RangeSource(cdn.url, new.length(), "test", patienceMs = 1_000), tmp.newFile("out.apk"))
                fail("built")
            } catch (_: RangeSource.Unreachable) {}
            assertEquals(0, Thread.getAllStackTraces().keys.count { it.name.startsWith("update-") })
        }
    }

    /** Off the Wi-Fi: called off while no byte arrives that could tell. */
    @Test fun oneCalledOffWhileTheNetworkIsAwayEnds() {
        val (old, new) = apks()
        Cdn(new, rate = 200_000).use { cdn ->
            val on = AtomicBoolean(true)
            thread { Thread.sleep(400); cdn.away = true; Thread.sleep(600); on.set(false) }
            val began = System.nanoTime()
            try {
                DeltaApk.build(old, RangeSource(cdn.url, new.length(), "test", alive = on::get), tmp.newFile("out.apk"))
                fail("built")
            } catch (_: CancellationException) {}
            assertTrue((System.nanoTime() - began) / 1_000_000 < 5_000)
        }
    }

    @Test fun oneCalledOffStopsDownloading() {
        val (old, new) = apks()
        Cdn(new, rate = 100_000).use { cdn ->
            val on = AtomicBoolean(true)
            thread { Thread.sleep(500); on.set(false) }
            try {
                DeltaApk.build(old, RangeSource(cdn.url, new.length(), "test"), tmp.newFile("out.apk"), on::get)
                fail("built")
            } catch (_: CancellationException) {}
            assertEquals(0, Thread.getAllStackTraces().keys.count { it.name.startsWith("update-") })
            Thread.sleep(300)
            val then = cdn.sent.get()
            Thread.sleep(400)
            assertEquals(then, cdn.sent.get())
        }
    }
}
