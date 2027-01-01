package me.yetone.alma.agents

import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.security.MessageDigest
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue

/**
 * The files agents sent, kept in the phone's cache: a transfer that stopped
 * goes on from the byte it had, and a file that is here already is opened
 * without fetching it again unless the computer's has changed.
 *
 * Each has a folder of its own, `<hash of key>/`, with the file under its own
 * name (the FileProvider hands it out as it is), `.part` while it comes, and
 * `.about`: what the computer said of the file, so that the rest is only ever
 * added to the same file. A computer that says nothing of the kind (an Alma
 * before 0.4.3222, of a file on a machine it reaches over SSH) has its file
 * fetched whole every time.
 */
class SentStore(private val root: File, private val cap: Long = 1L shl 30, private val quick: Long = 4_000) {
    /** What the computer said of the file: `tag` an ETag, else `modified`. */
    internal class About(val tag: String?, val modified: String?, val total: Long?, val done: Boolean) {
        val known get() = tag != null || modified != null
        fun text() = "1\n${tag.orEmpty()}\n${modified.orEmpty()}\n${total ?: ""}\n${if (done) "done" else ""}\n"

        companion object {
            fun of(text: String): About? {
                val l = text.split('\n')
                if (l.size < 5 || l[0] != "1") return null
                return About(l[1].ifEmpty { null }, l[2].ifEmpty { null }, l[3].toLongOrNull(), l[4] == "done")
            }
        }
    }

    private fun dir(key: String): File {
        val d = MessageDigest.getInstance("SHA-1").digest(key.toByteArray())
        return File(root, d.take(12).joinToString("") { "%02x".format(it) })
    }

    private fun part(dir: File) = File(dir, ".part")
    private fun note(dir: File) = File(dir, ".about")
    private fun about(dir: File): About? = runCatching { About.of(note(dir).readText()) }.getOrNull()

    /**
     * The file, whole. One try: when the link drops, what came stays and the
     * error is thrown; calling again goes on from there. `open` asks the
     * computer for the file with these headers. `progress`: the bytes here
     * and, when known, of how many, only while the file is coming.
     */
    suspend fun fetch(
        key: String,
        name: String,
        fixed: Boolean = false,
        open: suspend (Map<String, String>) -> Pair<RelayResponseHead, TunnelBody>,
        progress: (Long, Long?) -> Unit = { _, _ -> },
    ): File = withContext(Dispatchers.IO) {
        val dir = dir(key)
        dir.mkdirs()
        val file = File(dir, if (name == part(dir).name || name == note(dir).name) "file$name" else name)
        val part = part(dir)
        var about = about(dir)
        // The last byte came, and the app went before it could say so.
        if (about != null && !about.done && part.isFile && part.length() == about.total) about = finish(dir, part, file, about)
        val kept = about != null && about.done && file.isFile
        if (kept && fixed) {
            dir.setLastModified(System.currentTimeMillis())
            return@withContext file
        }
        if (kept && about!!.known) {
            // Here already: a quick look whether the computer's is another
            // by now. One that can't be asked, or has it no longer, leaves this.
            val ask = plain + if (about.tag != null) mapOf("If-None-Match" to about.tag!!) else mapOf("If-Modified-Since" to about.modified!!)
            val now = try {
                withTimeoutOrNull(quick) { open(ask) }
            } catch (_: Throwable) {
                null
            }
            // Asked to stop, or only a connection that closed (BackendShutDown is a cancellation too).
            currentCoroutineContext().ensureActive()
            if (now == null || now.first.status !in 200..299) {
                now?.second?.cancel()
                dir.setLastModified(System.currentTimeMillis())
                return@withContext file
            }
            return@withContext whole(dir, part, file, now, progress)
        }
        val had = part.length()
        if (had > 0 && about != null && about.known) {
            val got = open(plain + mapOf("Range" to "bytes=$had-", "If-Range" to (about.tag ?: about.modified!!)))
            val (head, body) = got
            if (head.status == 206) {
                val r = range(head.header("content-range"))
                if (r != null && r.first == had && (about.total == null || r.second == null || r.second == about.total)) {
                    return@withContext take(dir, part, file, About(about.tag, about.modified, r.second ?: about.total, false), had, body, progress)
                }
                // Another piece than the one asked for.
                body.cancel()
            } else if (head.status == 416) {
                body.cancel()
            } else {
                // Not the same file any more, or a refusal.
                return@withContext whole(dir, part, file, got, progress)
            }
        }
        part.delete()
        whole(dir, part, file, open(plain), progress)
    }

    private suspend fun whole(
        dir: File, part: File, file: File, got: Pair<RelayResponseHead, TunnelBody>, progress: (Long, Long?) -> Unit,
    ): File {
        val (head, body) = got
        if (head.status !in 200..299) {
            val text = runCatching { body.readAll().decodeToString() }.getOrNull()
            throw AgentError(HerdrSent.failure(head.status, text?.let { JsonValue.parse(it) }?.get("error")?.string))
        }
        part.delete()
        // A weak tag doesn't promise the same bytes.
        val tag = head.header("etag")?.takeUnless { it.startsWith("W/") || '\n' in it }
        val total = head.header("content-length")?.toLongOrNull()
        return take(dir, part, file, About(tag, head.header("last-modified")?.takeUnless { '\n' in it }, total, false), 0, body, progress)
    }

    /** Writes the body after the `had` bytes that are here. */
    private suspend fun take(
        dir: File, part: File, file: File, about: About, had: Long, body: TunnelBody, progress: (Long, Long?) -> Unit,
    ): File {
        var got = had
        try {
            // Said before the first byte: a part nobody can tell the file of is no use.
            note(dir).writeText(about.text())
            FileOutputStream(part, had > 0).use { out ->
                progress(got, about.total)
                for (chunk in body.chunks) {
                    out.write(chunk)
                    got += chunk.size
                    progress(got, about.total)
                }
            }
            currentCoroutineContext().ensureActive()
            if (about.total != null && got < about.total) throw IOException("the transfer stopped at $got of ${about.total}")
            if (about.total != null && got > about.total) {
                part.delete()
                throw IOException("more came than the file holds")
            }
        } catch (e: Throwable) {
            body.cancel()
            if (!about.known) part.delete()
            throw e
        }
        finish(dir, part, file, about)
        return file
    }

    private fun finish(dir: File, part: File, file: File, about: About): About {
        if (!part.renameTo(file)) {
            part.copyTo(file, overwrite = true)
            part.delete()
        }
        val done = About(about.tag, about.modified, about.total, true)
        note(dir).writeText(done.text())
        dir.setLastModified(System.currentTimeMillis())
        return done
    }

    /** Down to 90 % of the cap when over it, those used longest ago first; `busy` stay. */
    fun trim(busy: Collection<String>) {
        val stay = busy.mapTo(HashSet()) { dir(it).name }
        val all = root.listFiles { f -> f.isDirectory }.orEmpty().map { it to it.walkBottomUp().sumOf { f -> if (f.isFile) f.length() else 0L } }
        var sum = all.sumOf { it.second }
        if (sum <= cap) return
        for ((d, size) in all.sortedBy { it.first.lastModified() }) {
            if (sum <= cap / 10 * 9) break
            if (d.name in stay) continue
            d.deleteRecursively()
            sum -= size
        }
    }

    companion object {
        // The length is the file's own only when nothing packs the body on its way.
        private val plain = mapOf("Accept-Encoding" to "identity")

        /** `bytes 100-199/200`: where the piece starts, and the file's size. */
        internal fun range(value: String?): Pair<Long, Long?>? {
            val m = Regex("""\s*bytes\s+(\d+)-(\d+)/(\d+|\*)\s*""").matchEntire(value ?: return null) ?: return null
            return (m.groupValues[1].toLongOrNull() ?: return null) to m.groupValues[3].toLongOrNull()
        }

        private fun RelayResponseHead.header(name: String): String? =
            headers.entries.firstOrNull { it.key.equals(name, ignoreCase = true) }?.value?.trim()?.ifEmpty { null }
    }
}
