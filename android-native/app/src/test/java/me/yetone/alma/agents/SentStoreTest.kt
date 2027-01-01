package me.yetone.alma.agents

import java.io.File
import java.io.IOException
import java.nio.file.Files
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.runBlocking
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test

/** The transfers of the files agents sent: what a dropped link, a changed file and a computer that is off leave behind. */
class SentStoreTest {
    private val root: File = Files.createTempDirectory("sent").toFile()

    @After fun clean() { root.deleteRecursively() }

    /** A computer with one file, answering as Go's http.ServeContent does. */
    private class Computer(var data: ByteArray, var modified: String? = "Mon, 28 Dec 2026 10:00:00 GMT") {
        val asked = mutableListOf<Map<String, String>>()
        var status = 0
        var off = false
        /** The link drops after so many bytes of the next answer. */
        var dropAfter: Int? = null
        /** The reader is told nothing: the body just ends. */
        var quietly = false

        fun open(h: Map<String, String>): Pair<RelayResponseHead, TunnelBody> {
            asked += h
            if (off) throw IOException("unreachable")
            if (status != 0) return RelayResponseHead(status, emptyMap()) to body("""{"error":"no"}""".toByteArray(), 0)
            val stamp = modified
            val about = if (stamp != null) mapOf("Last-Modified" to stamp) else emptyMap()
            if (stamp != null && h["If-Modified-Since"] == stamp) return RelayResponseHead(304, about) to body(ByteArray(0), 0)
            val from = h["Range"]?.removePrefix("bytes=")?.removeSuffix("-")?.toInt()
            if (from != null && h["If-Range"] == stamp) {
                if (from >= data.size) return RelayResponseHead(416, about) to body(ByteArray(0), 0)
                return RelayResponseHead(206, about + mapOf("Content-Range" to "bytes $from-${data.size - 1}/${data.size}")) to body(data, from)
            }
            return RelayResponseHead(200, about + mapOf("content-length" to "${data.size}")) to body(data, 0)
        }

        private fun body(all: ByteArray, from: Int): TunnelBody {
            val ch = Channel<ByteArray>(Channel.UNLIMITED)
            val stop = dropAfter?.let { minOf(from + it, all.size) } ?: all.size
            var i = from
            while (i < stop) { val n = minOf(1000, stop - i); ch.trySend(all.copyOfRange(i, i + n)); i += n }
            ch.close(if (dropAfter != null && !quietly) IOException("dropped") else null)
            dropAfter = null
            return TunnelBody(ch) {}
        }
    }

    private fun bytes(n: Int, seed: Int = 1) = ByteArray(n) { (it * 31 + seed).toByte() }
    private fun get(store: SentStore, c: Computer, key: String = "k", name: String = "a.zip", tell: (Long, Long?) -> Unit = { _, _ -> }) =
        runBlocking { store.fetch(key, name, open = { c.open(it) }, progress = tell) }
    private fun drops(store: SentStore, c: Computer) = try { get(store, c); fail("whole") } catch (_: IOException) {}

    @Test fun goesOnWhereItStopped() {
        val c = Computer(bytes(50_000))
        c.dropAfter = 20_500
        drops(SentStore(root), c)
        // Another start of the app: only what is on the disk is known.
        val told = mutableListOf<Pair<Long, Long?>>()
        val f = get(SentStore(root), c) { a, b -> told += a to b }
        assertEquals("bytes=20500-", c.asked.last()["Range"])
        assertEquals(20_500L to 50_000L, told.first())
        assertEquals(50_000L to 50_000L, told.last())
        assertArrayEquals(c.data, f.readBytes())
        assertEquals("a.zip", f.name)
    }

    /** A body that ends early without an error isn't the file. */
    @Test fun aShortBodyIsNotTheFile() {
        val c = Computer(bytes(9_000))
        c.dropAfter = 4_000; c.quietly = true
        drops(SentStore(root), c)
        assertArrayEquals(c.data, get(SentStore(root), c).readBytes())
        assertEquals("bytes=4000-", c.asked.last()["Range"])
    }

    @Test fun aChangedFileStartsOver() {
        val c = Computer(bytes(30_000))
        c.dropAfter = 10_000
        drops(SentStore(root), c)
        c.data = bytes(25_000, 7); c.modified = "Tue, 29 Dec 2026 10:00:00 GMT"
        assertArrayEquals(c.data, get(SentStore(root), c).readBytes())
    }

    @Test fun aFileHereIsNotFetchedAgain() {
        val c = Computer(bytes(5_000))
        val s = SentStore(root)
        val f = get(s, c)
        var told = 0
        assertEquals(f, get(s, c) { _, _ -> told++ })
        assertEquals(c.modified, c.asked.last()["If-Modified-Since"])
        assertEquals(0, told)
        // The computer is off, or has it no longer: the phone's still opens.
        c.off = true
        assertArrayEquals(c.data, get(s, c).readBytes())
        c.off = false; c.status = 404
        assertArrayEquals(c.data, get(s, c).readBytes())
        // Written anew over there.
        c.status = 0; c.data = bytes(6_000, 3); c.modified = "Tue, 29 Dec 2026 10:00:00 GMT"
        assertArrayEquals(c.data, get(s, c).readBytes())
    }

    /** What never changes under its name isn't asked after at all. */
    @Test fun aFixedFileIsNotAskedAfter() {
        val c = Computer(bytes(5_000), modified = null)
        fun one() = runBlocking { SentStore(root).fetch("k", "a.mp4", fixed = true, open = { c.open(it) }, progress = { _, _ -> }) }
        c.dropAfter = 2_000
        try { one(); fail("whole") } catch (_: IOException) {}
        assertArrayEquals(c.data, one().readBytes())
        c.off = true
        assertArrayEquals(c.data, one().readBytes())
        assertEquals(2, c.asked.size)
    }

    /** A new version that stops halfway doesn't pass for the old one, and goes on as itself. */
    @Test fun aNewVersionThatStops() {
        val c = Computer(bytes(5_000))
        get(SentStore(root), c)
        c.data = bytes(8_000, 3); c.modified = "Tue, 29 Dec 2026 10:00:00 GMT"; c.dropAfter = 3_000
        drops(SentStore(root), c)
        assertArrayEquals(c.data, get(SentStore(root), c).readBytes())
        assertEquals("bytes=3000-", c.asked.last()["Range"])
    }

    /** A machine reached over SSH says nothing of its file: whole, every time. */
    @Test fun withoutAStampNothingIsKept() {
        val c = Computer(bytes(5_000), modified = null)
        c.dropAfter = 2_000
        drops(SentStore(root), c)
        c.data = bytes(5_000, 9)
        assertArrayEquals(c.data, get(SentStore(root), c).readBytes())
        c.data = bytes(5_000, 11)
        assertArrayEquals(c.data, get(SentStore(root), c).readBytes())
        assertTrue(c.asked.none { "Range" in it || "If-Modified-Since" in it })
    }

    @Test fun aRefusalIsSaid() {
        val c = Computer(bytes(10)).apply { status = 404 }
        try { get(SentStore(root), c); fail("opened") } catch (e: AgentError) { assertEquals("No longer on the computer", e.message) }
        c.status = 413
        try { get(SentStore(root), c); fail("opened") } catch (e: AgentError) { assertEquals("Too large to open here", e.message) }
    }

    /** The last byte came and the app went before the file had its name. */
    @Test fun allHereButNotNamed() {
        val c = Computer(bytes(5_000))
        val f = get(SentStore(root), c)
        val dir = f.parentFile!!
        f.renameTo(File(dir, ".part"))
        File(dir, ".about").writeText("1\n\n${c.modified}\n5000\n\n")
        c.off = true
        assertArrayEquals(c.data, get(SentStore(root), c).readBytes())
    }

    @Test fun filesDoNotShareAPlace() {
        val a = Computer(bytes(100)); val b = Computer(bytes(100, 5))
        val s = SentStore(root)
        val fa = get(s, a, "mac1\n/api/x"); val fb = get(s, b, "mac2\n/api/x")
        assertNotEquals(fa, fb)
        assertArrayEquals(a.data, fa.readBytes())
        assertArrayEquals(b.data, get(s, b, "mac2\n/api/x", ".part").readBytes())
    }

    @Test fun theOldestGoFirst() {
        val s = SentStore(root, cap = 10_600)
        val files = (0..4).map { get(s, Computer(bytes(3_000)), "k$it") }
        files.forEachIndexed { i, f -> f.parentFile!!.setLastModified(1_000_000L * (i + 1)) }
        s.trim(listOf("k0"))
        assertEquals(listOf(true, false, false, true, true), files.map { it.isFile })
        s.trim(emptyList())
        assertTrue(files[0].isFile)
    }

    @Test fun pieces() {
        assertEquals(100L to 200L, SentStore.range("bytes 100-199/200"))
        assertEquals(100L to null, SentStore.range("bytes 100-199/*"))
        assertNull(SentStore.range("bytes */200"))
        assertNull(SentStore.range(null))
        assertFalse(SentStore.About.of("2\n\n\n\n") != null)
    }
}
