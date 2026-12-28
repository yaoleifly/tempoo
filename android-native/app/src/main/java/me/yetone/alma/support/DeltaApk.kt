// Rebuilds a newer APK out of the one already installed plus only the bytes
// that changed. An APK is a zip whose entries are mostly stored or deflated
// the same way release after release (native libraries, fonts, images): an
// entry with the same method, CRC and sizes is the same compressed bytes, so
// it is copied from the installed APK instead of downloaded. Everything else
// (local headers, changed entries, the signing block, the central directory)
// is fetched from the release asset with HTTP range requests. The result is
// byte for byte the published APK, which the caller checks against the
// release's SHA-256 digest; any mismatch means a full download instead.
//
// Free of Android so it runs under unit tests.

package me.yetone.alma.support

import java.io.File
import java.io.IOException
import java.io.RandomAccessFile
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.nio.channels.FileChannel
import java.util.concurrent.CancellationException
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.atomic.AtomicReference
import kotlin.concurrent.thread

object DeltaApk {
    /** The newer APK, read by range. */
    interface Source {
        val size: Long
        /** Exactly [length] bytes at [offset], written to [sink] as they arrive. */
        fun read(offset: Long, length: Long, sink: (ByteArray, Int, Int) -> Unit)
        /** How many [read]s may run at once. */
        val lanes: Int get() = 1
        /** Ends the [read]s under way: the build has failed or was called off. */
        fun stop() {}
    }

    data class Entry(
        val name: String,
        val method: Int,
        val flags: Int,
        val crc: Long,
        val compressedSize: Long,
        val size: Long,
        val headerOffset: Long,
    ) {
        val key: Key get() = Key(method, crc, compressedSize, size)
    }

    data class Key(val method: Int, val crc: Long, val compressedSize: Long, val size: Long)

    /** Where the bytes of the new file come from, in file order, covering it whole. */
    sealed class Piece {
        abstract val at: Long
        abstract val length: Long
        data class Local(override val at: Long, override val length: Long, val from: Long) : Piece()
        data class Remote(override val at: Long, override val length: Long) : Piece()
    }

    class Plan(val pieces: List<Piece>, val size: Long) {
        val downloadBytes: Long get() = pieces.filterIsInstance<Piece.Remote>().sumOf { it.length }
        val requests: Int get() = pieces.count { it is Piece.Remote }
    }

    private const val EOCD_SIG = 0x06054b50
    private const val CD_SIG = 0x02014b50
    private const val LOCAL_SIG = 0x04034b50
    private const val TAIL = 64 * 1024L
    /** Entries smaller than this are not worth a separate request; neither is a gap smaller than this between two. */
    const val MIN_REUSE = 64 * 1024L

    /** The most one lane fetches in one request: long enough that asking costs little, short enough that the lanes end together. */
    const val PART = 512 * 1024L

    // MARK: - Reading zips

    private fun le(bytes: ByteArray, off: Int = 0, len: Int = bytes.size - off): ByteBuffer =
        ByteBuffer.wrap(bytes, off, len).order(ByteOrder.LITTLE_ENDIAN)

    /** (central directory offset, size) from the file's last bytes, which start at [tailStart]. */
    fun endOfCentralDirectory(tail: ByteArray): Pair<Long, Long> {
        for (i in tail.size - 22 downTo maxOf(0, tail.size - 22 - 0xFFFF)) {
            val b = le(tail)
            if (b.getInt(i) != EOCD_SIG) continue
            val commentLen = b.getShort(i + 20).toInt() and 0xFFFF
            if (i + 22 + commentLen != tail.size) continue
            val cdSize = b.getInt(i + 12).toLong() and 0xFFFFFFFFL
            val cdOffset = b.getInt(i + 16).toLong() and 0xFFFFFFFFL
            if (cdSize == 0xFFFFFFFFL || cdOffset == 0xFFFFFFFFL) throw IOException("zip64")
            return cdOffset to cdSize
        }
        throw IOException("no end of central directory")
    }

    fun centralDirectory(cd: ByteArray): List<Entry> {
        val b = le(cd)
        val out = ArrayList<Entry>()
        var p = 0
        while (p + 46 <= cd.size && b.getInt(p) == CD_SIG) {
            val flags = b.getShort(p + 8).toInt() and 0xFFFF
            val method = b.getShort(p + 10).toInt() and 0xFFFF
            val crc = b.getInt(p + 16).toLong() and 0xFFFFFFFFL
            val comp = b.getInt(p + 20).toLong() and 0xFFFFFFFFL
            val size = b.getInt(p + 24).toLong() and 0xFFFFFFFFL
            val nameLen = b.getShort(p + 28).toInt() and 0xFFFF
            val extraLen = b.getShort(p + 30).toInt() and 0xFFFF
            val commentLen = b.getShort(p + 32).toInt() and 0xFFFF
            val offset = b.getInt(p + 42).toLong() and 0xFFFFFFFFL
            if (comp == 0xFFFFFFFFL || size == 0xFFFFFFFFL || offset == 0xFFFFFFFFL) throw IOException("zip64")
            val name = String(cd, p + 46, nameLen, Charsets.UTF_8)
            out += Entry(name, method, flags, crc, comp, size, offset)
            p += 46 + nameLen + extraLen + commentLen
        }
        return out
    }

    /** The installed APK's entries by content, each with where its compressed bytes start. */
    fun localIndex(apk: File): Map<Key, Long> {
        RandomAccessFile(apk, "r").use { f ->
            val len = f.length()
            val tail = ByteArray(minOf(len, TAIL + 22).toInt())
            f.seek(len - tail.size); f.readFully(tail)
            val (cdOffset, cdSize) = endOfCentralDirectory(tail)
            val cd = ByteArray(cdSize.toInt())
            f.seek(cdOffset); f.readFully(cd)
            val header = ByteArray(30)
            val out = HashMap<Key, Long>()
            for (e in centralDirectory(cd)) {
                if (e.compressedSize < MIN_REUSE) continue
                f.seek(e.headerOffset); f.readFully(header)
                val h = le(header)
                if (h.getInt(0) != LOCAL_SIG) continue
                val nameLen = h.getShort(26).toInt() and 0xFFFF
                val extraLen = h.getShort(28).toInt() and 0xFFFF
                out.putIfAbsent(e.key, e.headerOffset + 30 + nameLen + extraLen)
            }
            return out
        }
    }

    // MARK: - Planning

    /**
     * Which bytes of the new APK can come from the installed one. A remote
     * entry's data is taken to end where the next record starts (less a
     * data descriptor when its flag says one follows); the last entry ends
     * at the APK signing block, or at the central directory without one.
     */
    fun plan(remote: List<Entry>, cdOffset: Long, signingBlockStart: Long, total: Long, local: Map<Key, Long>): Plan {
        val sorted = remote.sortedBy { it.headerOffset }
        val reuse = ArrayList<Piece.Local>()
        for ((i, e) in sorted.withIndex()) {
            if (e.compressedSize < MIN_REUSE) continue
            val from = local[e.key] ?: continue
            val next = sorted.getOrNull(i + 1)?.headerOffset ?: minOf(signingBlockStart, cdOffset)
            val descriptor = if (e.flags and 0x08 != 0) 16L else 0L
            val dataStart = next - descriptor - e.compressedSize
            if (dataStart <= e.headerOffset + 30) continue
            reuse += Piece.Local(dataStart, e.compressedSize, from)
        }
        // A short gap between two reused ranges costs a request more than its bytes.
        val pieces = ArrayList<Piece>()
        var at = 0L
        for (r in reuse) {
            if (r.at < at) continue
            if (r.at > at) pieces += Piece.Remote(at, r.at - at)
            pieces += r
            at = r.at + r.length
        }
        if (at < total) pieces += Piece.Remote(at, total - at)
        return Plan(merge(pieces), total)
    }

    /** Folds a reused range shorter than [MIN_REUSE] that sits between two fetches into one fetch. */
    private fun merge(pieces: List<Piece>): List<Piece> {
        val out = ArrayList<Piece>()
        for (p in pieces) {
            val last = out.lastOrNull()
            if (p is Piece.Remote && last is Piece.Remote) {
                out[out.size - 1] = Piece.Remote(last.at, p.at + p.length - last.at)
            } else if (p is Piece.Local && p.length < MIN_REUSE && last is Piece.Remote) {
                out[out.size - 1] = Piece.Remote(last.at, p.at + p.length - last.at)
            } else {
                out += p
            }
        }
        return out
    }

    // MARK: - Building

    /**
     * Reads the new APK's layout from [source], plans against [installed],
     * and writes the result to [out]. Returns the plan so callers can log
     * what it saved. [progress] gets the bytes downloaded so far and the
     * bytes it downloads in all: the parts that changed, not the whole APK,
     * or a bar measured against the APK stopped at the changed share (16%)
     * and the update was ready (Discord: fengweilin).
     */
    fun build(
        installed: File, source: Source, out: File,
        alive: () -> Boolean = { true },
        progress: (done: Long, total: Long) -> Unit = { _, _ -> },
    ): Plan {
        val total = source.size
        val tailLen = minOf(total, TAIL + 22)
        val tail = readAll(source, total - tailLen, tailLen)
        val (cdOffset, cdSize) = endOfCentralDirectory(tail)
        if (cdOffset + cdSize > total) throw IOException("bad central directory")
        // The central directory and the signing block's footer, in one request when the tail did not hold them.
        val headStart = maxOf(0L, cdOffset - 24)
        val head = if (headStart >= total - tailLen) {
            tail.copyOfRange((headStart - (total - tailLen)).toInt(), tail.size)
        } else {
            readAll(source, headStart, total - headStart)
        }
        val cd = head.copyOfRange((cdOffset - headStart).toInt(), (cdOffset - headStart + cdSize).toInt())
        val entries = centralDirectory(cd)
        var signingStart = cdOffset
        if (cdOffset >= 24) {
            val b = le(head)
            val magic = String(head, 8, 16, Charsets.US_ASCII)
            if (magic == "APK Sig Block 42") {
                val blockSize = b.getLong(0)
                signingStart = cdOffset - blockSize - 8
            }
        }
        val plan = plan(entries, cdOffset, signingStart, total, localIndex(installed))
        // The end of the file is here already: the directory was read from it.
        val parts = parts(plan.pieces, headStart)
        val toFetch = parts.sumOf { it.length }
        val fetched = AtomicLong()
        progress(0, toFetch)
        RandomAccessFile(installed, "r").use { src ->
            RandomAccessFile(out, "rw").use { dst ->
                dst.setLength(total)
                val to = dst.channel
                write(to, headStart, head, 0, head.size)
                val next = AtomicInteger()
                val broken = AtomicReference<Throwable?>()
                fun fail(t: Throwable) { if (broken.compareAndSet(null, t)) source.stop() }
                val crew = List(minOf(source.lanes, parts.size)) { lane ->
                    thread(name = "update-$lane", priority = Thread.NORM_PRIORITY - 1) {
                        try {
                            while (broken.get() == null) {
                                val part = parts.getOrNull(next.getAndIncrement()) ?: break
                                var at = part.at
                                source.read(part.at, part.length) { b, o, n ->
                                    if (!alive()) throw CancellationException("update called off")
                                    write(to, at, b, o, n)
                                    at += n
                                    progress(fetched.addAndGet(n.toLong()), toFetch)
                                }
                            }
                        } catch (t: Throwable) { fail(t) }
                    }
                }
                try {
                    for (p in plan.pieces) {
                        if (broken.get() != null) break
                        if (p is Piece.Local) copy(src.channel, p, to)
                    }
                } catch (t: Throwable) { fail(t) }
                // Every lane is out of the file before it is closed, or written anew by a full download.
                crew.forEach { it.join() }
                broken.get()?.let { throw it }
                if (dst.length() != total) throw IOException("built ${dst.length()} bytes, expected $total")
            }
        }
        return plan
    }

    /** What of [pieces] is still to download below [known], in requests of at most [PART], the longest first. */
    internal fun parts(pieces: List<Piece>, known: Long): List<Piece.Remote> = buildList {
        for (p in pieces) {
            if (p !is Piece.Remote) continue
            val end = minOf(p.at + p.length, known)
            var at = p.at
            while (at < end) {
                val n = minOf(PART, end - at)
                add(Piece.Remote(at, n))
                at += n
            }
        }
    }.sortedByDescending { it.length }

    private fun write(to: FileChannel, at: Long, b: ByteArray, o: Int, n: Int) {
        val from = ByteBuffer.wrap(b, o, n)
        var pos = at
        while (from.hasRemaining()) pos += to.write(from, pos)
    }

    private fun copy(from: FileChannel, p: Piece.Local, to: FileChannel) {
        to.position(p.at)
        var done = 0L
        while (done < p.length) {
            val n = from.transferTo(p.from + done, p.length - done, to)
            if (n <= 0) throw IOException("installed APK ended early")
            done += n
        }
    }

    private fun readAll(source: Source, offset: Long, length: Long): ByteArray {
        val out = java.io.ByteArrayOutputStream(length.toInt())
        source.read(offset, length) { b, o, n -> out.write(b, o, n) }
        if (out.size().toLong() != length) throw IOException("short read")
        return out.toByteArray()
    }
}
