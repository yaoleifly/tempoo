// A `file` part that isn't a picture, on either side of the chat: a video
// (`alma send video`, or one picked from the library) plays in the chat; any
// other file is a card that opens it. Replies used to drop these parts, so a
// video Alma sent never showed on the phone at all (yetone, 2026-12-21).
// Their url is the computer's (http://localhost:23001/api/gallery/cache/…, or
// a file on it); the bytes come over whatever link the phone has, as
// pictures do (AlmaApi.backendImagePath). Port of Chat/ChatFileParts.swift.

package me.yetone.alma.chat

import android.content.Context
import android.media.MediaMetadataRetriever
import android.net.Uri
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import me.yetone.alma.agents.HerdrSent
import me.yetone.alma.agents.LocalHerdrComputer
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.SpinnerSize
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.pressable
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.OwnTraffic
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Haptics
import java.io.File
import java.net.URI
import java.net.URL

object ChatFileParts {
    /** A part the chat shows as a file (video or card): a file that isn't a picture. */
    fun isFile(p: Part): Boolean = p.kind == PartKind.File && !(p.mediaType ?: "").startsWith("image/")

    fun name(p: Part): String = name(p.filename, p.url, p.mediaType)

    /** The file's name: as sent, else the url's last path segment, given the
     *  media type's extension when it has none (the viewer goes by it). */
    fun name(filename: String?, url: String?, mediaType: String?): String {
        var name = filename?.trim().orEmpty().substringAfterLast('/').substringAfterLast('\\')
        if (name.isEmpty() && url != null && !url.startsWith("data:")) {
            val path = runCatching { URI(url).path }.getOrNull() ?: url.substringBefore('?')
            name = path.substringAfterLast('/')
        }
        if (name.isEmpty() || name == "." || name == "..") name = "File"
        if (extension(name).isEmpty()) mediaExtension(mediaType)?.let { name += ".$it" }
        return name
    }

    fun isVideo(p: Part): Boolean = isVideo(p.filename ?: p.url, p.mediaType)

    /** Video the phone can play: MP4 and QuickTime, not WebM or Matroska
     *  (kept with iOS, so both phones show the same card). */
    fun isVideo(nameOrUrl: String?, mediaType: String?): Boolean {
        val type = (mediaType ?: "").lowercase()
        val src = (nameOrUrl ?: "").let { if (it.startsWith("data:")) "" else it.substringBefore('?').substringBefore('#') }
        val ext = extension(src.substringAfterLast('/')).lowercase()
        if (type.startsWith("video/")) return !type.contains("webm") && ext != "webm" && ext != "mkv"
        return ext in setOf("mp4", "m4v", "mov")
    }

    internal fun extension(name: String): String {
        val dot = name.lastIndexOf('.')
        return if (dot <= 0 || dot == name.length - 1) "" else name.substring(dot + 1)
    }

    private fun mediaExtension(type: String?): String? = when ((type ?: "").lowercase()) {
        "video/mp4" -> "mp4"
        "video/quicktime" -> "mov"
        "video/x-m4v" -> "m4v"
        "audio/mpeg" -> "mp3"
        "audio/mp4", "audio/x-m4a" -> "m4a"
        "audio/wav", "audio/x-wav" -> "wav"
        "application/pdf" -> "pdf"
        "text/plain" -> "txt"
        "text/markdown" -> "md"
        "text/html" -> "html"
        "application/json" -> "json"
        "application/zip" -> "zip"
        else -> null
    }

    /** A remote video on the open web: it streams, nothing to bring over. */
    fun streamsDirectly(url: String): Boolean =
        AlmaApi.backendImagePath(url) == null && (url.startsWith("http://") || url.startsWith("https://"))

    class Failure(message: String) : Exception(message)

    /**
     * The file at [url], copied to the phone under [name] (players and
     * viewers go by the extension). A computer's file comes over the link,
     * streamed to disk; gallery-cache files never change under their name,
     * so one brought over before is used again.
     */
    suspend fun fetch(context: Context, app: AppModel?, computer: String?, url: String, name: String): File {
        val dir = File(context.cacheDir, "share/chat/" + Integer.toHexString(url.hashCode()))
        val file = File(dir, name)
        val path = AlmaApi.backendImagePath(url)
        if (path != null && AlmaApi.isImmutable(path) && file.length() > 0) return file
        val tmp = File(dir, ".${file.name}.part")
        if (path != null) {
            val backend = app?.backend(computer) ?: throw Failure("Not connected to your computer.")
            val (head, body) = OwnTraffic.on { backend.stream("GET", path) }
            if (head.status !in 200..299) {
                runCatching { body.cancel() }
                throw Failure(if (head.status == 404) "This file is no longer on your computer." else "Couldn't open")
            }
            try {
                withContext(Dispatchers.IO) {
                    dir.mkdirs()
                    tmp.outputStream().use { out -> for (chunk in body.chunks) { OwnTraffic.heard(); out.write(chunk) } }
                }
            } catch (e: Throwable) {
                runCatching { body.cancel() }
                tmp.delete()
                throw e
            }
        } else {
            // A data: URL (a file still on its way up) or one on the open web.
            val bytes = withContext(Dispatchers.IO) {
                when {
                    url.startsWith("data:") -> dataBytes(url) ?: throw Failure("Couldn't open")
                    url.startsWith("http://") || url.startsWith("https://") -> URL(url).readBytes()
                    else -> throw Failure("Couldn't open")
                }
            }
            withContext(Dispatchers.IO) {
                dir.mkdirs()
                tmp.writeBytes(bytes)
            }
        }
        withContext(Dispatchers.IO) {
            if (!tmp.renameTo(file)) {
                tmp.copyTo(file, overwrite = true)
                tmp.delete()
            }
        }
        return file
    }

    /** What a `data:` URL holds, or null when it is malformed. */
    fun dataBytes(url: String): ByteArray? {
        val comma = url.indexOf(',')
        if (!url.startsWith("data:") || comma < 0) return null
        val body = url.substring(comma + 1)
        return runCatching {
            if (url.substring(0, comma).endsWith(";base64")) java.util.Base64.getMimeDecoder().decode(body)
            else AlmaApi.percentDecoded(body).toByteArray(Charsets.UTF_8)
        }.getOrNull()
    }

    /** The clip's width over its height as it is shown (rotation applied). */
    suspend fun aspect(file: File): Float? = withContext(Dispatchers.IO) {
        val r = MediaMetadataRetriever()
        try {
            r.setDataSource(file.path)
            val w = r.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_WIDTH)?.toFloatOrNull() ?: return@withContext null
            val h = r.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_HEIGHT)?.toFloatOrNull() ?: return@withContext null
            val turn = r.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_ROTATION)?.toIntOrNull() ?: 0
            if (w <= 0f || h <= 0f) null else if (turn % 180 != 0) h / w else w / h
        } catch (_: Throwable) {
            null
        } finally {
            runCatching { r.release() }
        }
    }
}

/** One non-picture file part, in a reply or the user's own bubble. */
@Composable
fun ChatFilePart(part: Part) {
    val name = ChatFileParts.name(part)
    val url = part.url ?: ""
    when {
        url.isEmpty() -> FileChip(name, part.mediaType ?: "")
        ChatFileParts.isVideo(part) -> ChatVideoCard(url, name)
        else -> ChatFileCard(url, name, part.mediaType ?: "")
    }
}

/** A file: a tap brings it over and opens it in the app that views its kind. */
@Composable
fun ChatFileCard(url: String, name: String, mediaType: String) {
    val app = LocalApp.current
    val computer = LocalHerdrComputer.current
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var busy by remember(url) { mutableStateOf(false) }
    var error by remember(url) { mutableStateOf<String?>(null) }
    FileChip(
        name, mediaType,
        Modifier.testTag("chat.file").semantics { contentDescription = name }.pressable(enabled = !busy) {
            busy = true
            error = null
            scope.launch {
                try {
                    FileViewer.show(context, ChatFileParts.fetch(context, app, computer, url, name))
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Throwable) {
                    error = if (e is ChatFileParts.Failure) e.message else ErrorText.of(e, "Couldn't open")
                    Haptics.notify(Haptics.Notify.Error)
                }
                busy = false
            }
        },
        detail = error,
        busy = busy,
    )
}

/**
 * A video in the chat: a quiet card with a play button. A tap brings the
 * clip over and plays it full screen on a page of its own (FileViewer); it
 * played inside the bubble, too small to watch (Discord: TheSiren).
 */
@Composable
fun ChatVideoCard(url: String, name: String) {
    val app = LocalApp.current
    val computer = LocalHerdrComputer.current
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var aspect by remember(url) { mutableFloatStateOf(16f / 9f) }
    var loading by remember(url) { mutableStateOf(false) }
    var failure by remember(url) { mutableStateOf<String?>(null) }
    val shape = RoundedCornerShape(14.dp)

    fun play() {
        if (loading) return
        Haptics.selection()
        if (ChatFileParts.streamsDirectly(url)) {
            FileViewer.video(name, Uri.parse(url))
            return
        }
        loading = true
        failure = null
        scope.launch {
            try {
                val file = ChatFileParts.fetch(context, app, computer, url, name)
                FileViewer.video(name, Uri.fromFile(file))
                ChatFileParts.aspect(file)?.let { aspect = it }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                failure = if (e is ChatFileParts.Failure) e.message else ErrorText.of(e, "Couldn't open")
            }
            loading = false
        }
    }

    Box(
        Modifier
            .widthIn(max = 300.dp)
            .heightIn(max = 380.dp)
            .aspectRatio(aspect)
            .clip(shape)
            .background(Theme.Surface.code),
        contentAlignment = Alignment.Center,
    ) {
        Box(
            Modifier
                .fillMaxSize()
                .testTag("chat.video")
                .semantics {
                    contentDescription = name
                    stateDescription = failure ?: if (loading) "Loading…" else ""
                }
                .pressable(enabled = !loading) { play() },
            contentAlignment = Alignment.Center,
        ) {
            Box(
                Modifier.size(52.dp).clip(CircleShape).background(Theme.Surface.background.copy(alpha = 0.92f)),
                contentAlignment = Alignment.Center,
            ) {
                if (loading) Spinner(SpinnerSize.small)
                else Sym(
                    if (failure == null) "play.fill" else "arrow.clockwise", 20.dp, Theme.Text.primary,
                    Modifier.offset(x = if (failure == null) 2.dp else 0.dp),
                )
            }
            T(
                failure ?: name, IosFont.caption2, Theme.Text.secondary,
                Modifier.align(Alignment.BottomStart).padding(start = 10.dp, end = 10.dp, bottom = 8.dp),
                maxLines = 1, overflow = TextOverflow.MiddleEllipsis,
            )
        }
    }
}
