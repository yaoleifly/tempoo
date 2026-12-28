// Web links in chat, the way the desktop shows them: the site's favicon in
// front of the link, sitting in the line like a glyph. Typed text gets its
// links found and made tappable; markdown gets a favicon before each link.
// Port of Markdown/WebLinks.swift.

package me.yetone.alma.markdown

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Canvas
import android.graphics.Paint
import android.graphics.PorterDuff
import android.graphics.PorterDuffColorFilter
import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.InlineTextContent
import androidx.compose.foundation.text.appendInlineContent
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.Placeholder
import androidx.compose.ui.text.PlaceholderVerticalAlign
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withLink
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.GlobalScope
import kotlinx.coroutines.async
import kotlinx.coroutines.withContext
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.untrackedCjk
import java.net.HttpURLConnection
import java.net.URI
import java.net.URL
import java.net.URLEncoder
import java.util.concurrent.ConcurrentHashMap
import me.yetone.alma.support.sharedIntStateOf

object WebLinks {
    sealed class Part {
        data class Text(val text: String) : Part()
        data class Link(val url: String, val host: String) : Part()
    }

    // An http(s) address inside plain text. It stops at whitespace, at
    // brackets and quotes, and at CJK punctuation, since a URL typed into
    // Chinese or Japanese text runs straight into the next word.
    private const val urlBody = """https?://[^\s<>"'`，。！？；：、（）【】《》「」『』“”‘’]+"""
    private val urlInText = Regex(urlBody, RegexOption.IGNORE_CASE)

    /** The hostname a link belongs to, without `www.`. */
    fun host(url: String): String? {
        val uri = runCatching { URI(url) }.getOrNull() ?: return null
        val scheme = uri.scheme?.lowercase() ?: return null
        if (scheme != "http" && scheme != "https") return null
        val host = uri.host ?: return null
        if (host.isEmpty()) return null
        return if (host.startsWith("www.")) host.substring(4) else host
    }

    class Match(val range: IntRange, val url: String, val host: String)

    /** The links in `text` with the punctuation that ends the sentence, or a
     *  closing bracket the link didn't open, left out. */
    fun matches(text: String): List<Match> = urlInText.findAll(text).mapNotNull { m ->
        var s = m.value
        while (s.isNotEmpty()) {
            val last = s.last()
            if (".,;:!?*_~".contains(last)) {
                s = s.dropLast(1)
            } else if (last == ')' && s.count { it == '(' } < s.count { it == ')' }) {
                s = s.dropLast(1)
            } else if (last == ']' && !s.contains('[')) {
                s = s.dropLast(1)
            } else {
                break
            }
        }
        val host = host(s) ?: return@mapNotNull null
        Match(m.range.first until m.range.first + s.length, s, host)
    }.toList()

    /** Plain text cut into its words and its links. */
    fun split(text: String): List<Part> {
        val out = ArrayList<Part>()
        var cursor = 0
        for (m in matches(text)) {
            if (m.range.first > cursor) out += Part.Text(text.substring(cursor, m.range.first))
            out += Part.Link(m.url, m.host)
            cursor = m.range.last + 1
        }
        if (cursor < text.length) out += Part.Text(text.substring(cursor))
        return out
    }

    private val indexPage = Regex("""^index\.[a-z]+$""", RegexOption.IGNORE_CASE)

    /** A short readable label for a bare URL: `host/path`, with the middle of
     *  a long path folded into `…` so the last segment survives. The desktop's
     *  describeUrl. */
    fun describe(url: String): String {
        val host = host(url) ?: return url
        val path = runCatching { URI(url).path }.getOrNull() ?: ""
        val segments = path.split("/").filter { it.isNotEmpty() && !indexPage.matches(it) }
        val last = segments.lastOrNull() ?: return host
        val maxLabel = 48
        val maxTail = 28
        val full = (listOf(host) + segments).joinToString("/")
        if (full.length <= maxLabel) return full
        val tail = if (last.length > maxTail) last.take(maxTail - 1) + "…" else last
        if (segments.size == 1) return "$host/$tail"
        val head = segments[0]
        val withHead = if (segments.size == 2) "$host/$head/$tail" else "$host/$head/…/$tail"
        return if (withHead.length <= maxLabel) withHead else "$host/…/$tail"
    }

    /** The inline-content id a favicon goes under in an AnnotatedString. */
    fun inlineID(host: String): String = "favicon:$host"

    /** The room a favicon takes in a line: cap height, centred on the text beside it. */
    fun placeholder(density: Density): Placeholder = with(density) {
        Placeholder((Favicons.side + Favicons.gap).dp.toSp(), Favicons.side.dp.toSp(), PlaceholderVerticalAlign.TextCenter)
    }

    /** Inline content for the favicons of `hosts`, drawn bare; not [drawn], only their room. */
    fun inlineContent(hosts: Collection<String>, density: Density, drawn: Boolean = true): Map<String, InlineTextContent> {
        if (hosts.isEmpty()) return emptyMap()
        val placeholder = placeholder(density)
        return hosts.toSet().associate { host -> inlineID(host) to InlineTextContent(placeholder) { if (drawn) FaviconGlyph(host) } }
    }

    /** The favicons [appendFavicon] put in: whose, and where. */
    fun AnnotatedString.favicons(): List<AnnotatedString.Range<String>> =
        getStringAnnotations(INLINE_CONTENT, 0, length).mapNotNull { r ->
            if (r.item.startsWith("favicon:")) AnnotatedString.Range(r.item.removePrefix("favicon:"), r.start, r.end) else null
        }

    /** The tag `appendInlineContent` marks its places with (Compose keeps the name to itself). */
    private const val INLINE_CONTENT = "androidx.compose.foundation.text.inlineContent"

    /** Puts a site's favicon into a string being built, if it is fetched;
     *  returns false (and the caller asks for it) when it isn't yet. */
    fun AnnotatedString.Builder.appendFavicon(host: String): Boolean {
        if (Favicons.cached(host) == null) return false
        appendInlineContent(inlineID(host), "⁠")
        return true
    }
}

/**
 * Favicons, fetched once per host and drawn bare at cap height, corners
 * softened. A dark mark on a clear ground (GitHub's) would vanish on a dark
 * bubble, so that kind alone is drawn in a mid grey that reads on both.
 */
object Favicons {
    /** A body line's cap height: a plate this tall centres on the text beside it. */
    const val side = 13f
    const val gap = 4f

    /** A fetched icon, or null for a host that has none (drawn as a globe). */
    class Glyph(val image: ImageBitmap?)

    private val done = ConcurrentHashMap<String, Glyph>()
    private val inflight = ConcurrentHashMap<String, Deferred<Glyph>>()

    /** Bumped as each glyph arrives, so text that left one out rebuilds. */
    val version = sharedIntStateOf(0)

    fun cached(host: String): Glyph? = done[host]

    /** For tests: [host]'s icon without the network; null for a site that has none. */
    internal fun put(host: String, image: ImageBitmap?) {
        if (done.put(host, Glyph(image)) == null) version.intValue += 1
    }

    @OptIn(kotlinx.coroutines.DelicateCoroutinesApi::class)
    suspend fun glyph(host: String): Glyph {
        done[host]?.let { return it }
        val task = inflight.getOrPut(host) { GlobalScope.async(Dispatchers.IO) { fetch(host) } }
        val g = task.await()
        if (done.put(host, g) == null) withContext(Dispatchers.Main) { version.intValue += 1 }
        inflight.remove(host)
        return g
    }

    private fun fetch(host: String): Glyph {
        val domain = URLEncoder.encode(host, "UTF-8")
        for (source in listOf("https://www.google.com/s2/favicons?domain=$domain&sz=64", "https://$domain/favicon.ico")) {
            val bitmap = runCatching {
                val c = URL(source).openConnection() as HttpURLConnection
                c.connectTimeout = 8000
                c.readTimeout = 8000
                try {
                    if (c.responseCode != 200) null else c.inputStream.use { BitmapFactory.decodeStream(it) }
                } finally {
                    c.disconnect()
                }
            }.getOrNull() ?: continue
            val mark = if (isDarkGlyph(bitmap)) tinted(bitmap, SystemGray) else bitmap
            return Glyph(mark.asImageBitmap())
        }
        return Glyph(null)
    }

    /** UIColor.systemGray (#8E8E93): the same in light and dark. */
    private const val SystemGray = 0xFF8E8E93.toInt()

    private fun tinted(src: Bitmap, color: Int): Bitmap {
        val out = Bitmap.createBitmap(src.width, src.height, Bitmap.Config.ARGB_8888)
        Canvas(out).drawBitmap(src, 0f, 0f, Paint().apply { colorFilter = PorterDuffColorFilter(color, PorterDuff.Mode.SRC_IN) })
        return out
    }

    /** A colourless, dark mark with see-through ground: the kind that needs
     *  recolouring to show on a dark bubble. */
    private fun isDarkGlyph(icon: Bitmap): Boolean {
        val n = 16
        val small = Bitmap.createScaledBitmap(icon.copy(Bitmap.Config.ARGB_8888, false), n, n, true)
        val px = IntArray(n * n)
        small.getPixels(px, 0, n, 0, 0, n, n)
        var clear = 0
        var inked = 0
        var light = 0.0
        var tint = 0.0
        for (c in px) {
            val a = ((c ushr 24) and 0xFF) / 255.0
            if (a < 0.1) { clear += 1; continue }
            // getPixels is unpremultiplied already.
            val r = ((c shr 16) and 0xFF) / 255.0
            val g = ((c shr 8) and 0xFF) / 255.0
            val b = (c and 0xFF) / 255.0
            inked += 1
            light += 0.299 * r + 0.587 * g + 0.114 * b
            tint += maxOf(r, g, b) - minOf(r, g, b)
        }
        if (inked == 0 || clear <= n * n / 5) return false
        return light / inked < 0.3 && tint / inked < 0.15
    }
}

/** One favicon at cap height, corners softened, with the gap after it. */
@Composable
fun FaviconGlyph(host: String) {
    val glyph = Favicons.cached(host)
    Box(Modifier.fillMaxSize().padding(end = Favicons.gap.dp), contentAlignment = Alignment.Center) {
        val image = glyph?.image
        if (image != null) {
            Image(image, null, Modifier.size(Favicons.side.dp).clip(RoundedCornerShape(3.dp)), contentScale = ContentScale.Fit)
        } else if (glyph != null) {
            Sym("globe", TextStyle(fontSize = with(LocalDensity.current) { Favicons.side.dp.toSp() }), Sys.secondaryLabel)
        }
    }
}

/** Asks for the favicons of `hosts`; the text rebuilds as each arrives. */
@Composable
fun LoadFavicons(hosts: Collection<String>) {
    val missing = hosts.filter { Favicons.cached(it) == null }.toSet()
    if (missing.isEmpty()) return
    LaunchedEffect(missing) { missing.forEach { Favicons.glyph(it) } }
}

/**
 * Typed text with its links made tappable, each behind its site's favicon:
 * underlined, in the text's own colour (on a bubble the accent is lost, and
 * Messages draws them this way).
 */
private const val MAX_GLYPHS = 24

@Composable
fun LinkedText(text: String, style: TextStyle, color: Color, modifier: Modifier = Modifier) {
    val parts = remember(text) { WebLinks.split(text) }
    val version = Favicons.version.intValue
    // Favicons on the first MAX_GLYPHS links only (iOS 3afec508): a prompt
    // with hundreds of links stays plain underlined links past that.
    val hosts = parts.mapNotNull { (it as? WebLinks.Part.Link)?.host }.take(MAX_GLYPHS)
    LoadFavicons(hosts.distinct())
    val annotated = remember(parts, color, version) {
        var glyphed = 0
        buildAnnotatedString {
            for (part in parts) when (part) {
                is WebLinks.Part.Text -> append(part.text)
                is WebLinks.Part.Link -> {
                    if (glyphed < MAX_GLYPHS) { glyphed += 1; with(WebLinks) { appendFavicon(part.host) } }
                    withLink(LinkAnnotation.Url(part.url, TextLinkStyles(SpanStyle(color = color, textDecoration = TextDecoration.Underline)))) {
                        append(WebLinks.describe(part.url))
                    }
                }
            }
        }.untrackedCjk()
    }
    val density = LocalDensity.current
    // A find match or a quoted passage marked behind the words.
    val marker = LocalTextMarker.current
    val marks = remember(marker, annotated) { marker?.marks(MarkText(annotated.text)).orEmpty() }
    val layout = remember { mutableStateOf<androidx.compose.ui.text.TextLayoutResult?>(null) }
    Text(
        annotated, modifier.textMarks(marks, style.fontSize) { layout.value },
        color = color, style = style, inlineContent = WebLinks.inlineContent(hosts, density),
        onTextLayout = { layout.value = it },
    )
}
