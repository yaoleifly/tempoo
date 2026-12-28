package me.yetone.alma.support

import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.File
import java.io.RandomAccessFile
import java.util.Random
import java.util.zip.CRC32
import java.util.zip.ZipEntry
import java.util.zip.ZipOutputStream

class DeltaApkTest {
    @get:Rule val tmp = TemporaryFolder()

    private class FileSource(private val f: File) : DeltaApk.Source {
        var requests = 0
        var bytes = 0L
        override val size: Long get() = f.length()
        override fun read(offset: Long, length: Long, sink: (ByteArray, Int, Int) -> Unit) {
            requests++; bytes += length
            RandomAccessFile(f, "r").use { r ->
                r.seek(offset)
                val buf = ByteArray(length.toInt())
                r.readFully(buf)
                sink(buf, 0, buf.size)
            }
        }
    }

    private fun random(seed: Long, n: Int) = ByteArray(n).also { Random(seed).nextBytes(it) }

    private fun zip(f: File, entries: List<Triple<String, ByteArray, Boolean>>, trailer: ByteArray? = null) {
        ZipOutputStream(f.outputStream()).use { z ->
            for ((name, data, stored) in entries) {
                val e = ZipEntry(name)
                if (stored) {
                    e.method = ZipEntry.STORED
                    e.size = data.size.toLong(); e.compressedSize = data.size.toLong()
                    e.crc = CRC32().also { it.update(data) }.value
                }
                z.putNextEntry(e); z.write(data); z.closeEntry()
            }
        }
    }

    @Test fun rebuildsTheNewFileFromUnchangedEntries() {
        val lib = random(1, 3_000_000)
        val font = random(9, 800_000)
        val old = tmp.newFile("old.apk")
        val new = tmp.newFile("new.apk")
        zip(old, listOf(
            Triple("AndroidManifest.xml", random(2, 3000), false),
            Triple("classes.dex", random(3, 2_000_000), true),
            Triple("lib/arm64-v8a/libbig.so", lib, true),
            Triple("res/a.ttf", font, false),
        ))
        // Renamed font (resource shrinking renames), new dex, new manifest, an extra small file.
        zip(new, listOf(
            Triple("AndroidManifest.xml", random(4, 3100), false),
            Triple("classes.dex", random(5, 2_100_000), true),
            Triple("lib/arm64-v8a/libbig.so", lib, true),
            Triple("res/Zq.ttf", font, false),
            Triple("assets/new.txt", "hello".toByteArray(), false),
        ))
        val out = tmp.newFile("out.apk")
        val src = FileSource(new)
        var last = -1L to -1L
        val plan = DeltaApk.build(old, src, out) { done, total -> last = done to total }
        assertArrayEquals(new.readBytes(), out.readBytes())
        // The bar fills to the end: measured against the bytes that travel, not the APK.
        assertEquals(last.second, last.first)
        assertTrue(last.second in 1..plan.downloadBytes)
        assertTrue("downloaded ${plan.downloadBytes} of ${new.length()}", plan.downloadBytes < new.length() - lib.size - font.size)
        assertTrue(src.requests < 10)
    }

    @Test fun anUnrelatedApkStillComesOutWhole() {
        val old = tmp.newFile("old.apk")
        val new = tmp.newFile("new.apk")
        zip(old, listOf(Triple("x", random(6, 200_000), true)))
        zip(new, listOf(Triple("y", random(7, 300_000), true), Triple("z", random(8, 100_000), false)))
        val out = tmp.newFile("out.apk")
        val plan = DeltaApk.build(old, FileSource(new), out)
        assertArrayEquals(new.readBytes(), out.readBytes())
        assertEquals(new.length(), plan.downloadBytes)
    }

    /** Two real APKs: ALMA_DELTA_OLD / ALMA_DELTA_NEW (skipped without them). */
    @Test fun realApks() {
        val oldPath = System.getenv("ALMA_DELTA_OLD") ?: return
        val newPath = System.getenv("ALMA_DELTA_NEW") ?: return
        val new = File(newPath)
        val out = tmp.newFile("out.apk")
        val src = FileSource(new)
        val plan = DeltaApk.build(File(oldPath), src, out)
        println("real: downloaded ${plan.downloadBytes} of ${plan.size} in ${plan.requests} requests")
        assertArrayEquals(new.readBytes(), out.readBytes())
    }
}
