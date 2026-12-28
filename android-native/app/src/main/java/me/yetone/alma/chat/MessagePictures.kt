package me.yetone.alma.chat

/**
 * One picture a message shows. The desktop sends a long picture as
 * overlapping parts ("shot (1 of 3).jpg"…) so that a model can read it;
 * a person sent one picture, and sees one: the server lays the parts over
 * each other again ([url]). A server that can't has no such picture, and
 * then each of [parts] is shown by itself.
 */
internal data class MessagePicture(val id: String, val url: String, val parts: List<String> = emptyList())

private val CUT_NAME = Regex("""^(.*) \((\d+) of (\d+)\)\.(?:jpg|png)$""")
private const val CACHE = "/api/gallery/cache/"
private const val CUT_MOST = 8

internal val Part.isPicture get() = (mediaType ?: "").startsWith("image/")

/** What files[k] shows; null when an earlier part shows it already. */
internal fun messagePictureAt(files: List<Part>, k: Int): MessagePicture? {
    val own = MessagePicture(files[k].id, files[k].url ?: "")
    val name = CUT_NAME.find(files[k].filename ?: "") ?: return own
    val (base, i, n) = name.destructured
    val at = i.toIntOrNull() ?: return own
    val count = n.toIntOrNull() ?: return own
    val first = k - (at - 1)
    if (count !in 2..CUT_MOST || at !in 1..count || first < 0 || first + count > files.size) return own
    val run = files.subList(first, first + count)
    val urls = run.mapIndexed { j, p ->
        val m = CUT_NAME.find(p.filename ?: "")?.destructured ?: return own
        if (m.component1() != base || m.component2() != "${j + 1}" || m.component3() != n) return own
        p.url ?: return own
    }
    val server = urls[0].substringBefore(CACHE, "\n") + CACHE
    val stored = urls.map { it.removePrefix(server) }
    if (urls.any { !it.startsWith(server) } || stored.any { f -> f.isEmpty() || f.any { it in "/?#%," } }) return own
    if (at != 1) return null
    return MessagePicture(files[k].id, server + "joined/" + stored.joinToString(","), urls)
}

internal fun messagePictures(files: List<Part>): List<MessagePicture> =
    files.indices.filter { files[it].isPicture }.mapNotNull { messagePictureAt(files, it) }
