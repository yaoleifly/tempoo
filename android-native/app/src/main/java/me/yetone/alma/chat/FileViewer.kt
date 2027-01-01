// A video plays on a page of its own, full screen, and a Markdown or text
// file opens in a reader in the app, as does a link in a message to a file
// on the computer ([plan.md](/Users/me/plan.md), file:///…). A video only
// played inside its bubble, a .md went to whatever the phone had for it
// (often nothing), and a file link did nothing (Discord: TheSiren). Port of
// Chat/FileLinkOpen.swift; the desktop opens the same links in its Files
// tab (mx_links.go, mxFileLinkPath).

package me.yetone.alma.chat

import android.content.Context
import android.net.Uri
import android.widget.MediaController
import android.widget.VideoView
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import me.yetone.alma.agents.HerdrSent
import me.yetone.alma.agents.SentDownload
import me.yetone.alma.agents.SentDownloads
import me.yetone.alma.app.AppModel
import me.yetone.alma.artifacts.SourceView
import me.yetone.alma.design.FullScreenCover
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.pressable
import me.yetone.alma.markdown.MarkdownDocument
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Haptics
import java.io.File
import me.yetone.alma.support.sharedStateOf

object FileViewer {
    sealed interface Shown { val name: String }
    data class Loading(override val name: String, val coming: SentDownload? = null) : Shown
    data class Video(override val name: String, val uri: Uri) : Shown
    data class Text(override val name: String, val text: String, val markdown: Boolean) : Shown
    data class Failed(override val name: String, val message: String) : Shown

    /** What is open over the app, or null. */
    var shown by sharedStateOf<Shown?>(null)
        private set

    private val scope by lazy { CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate) }
    private var job: Job? = null
    private const val TEXT_LIMIT = 400_000

    fun isMarkdown(name: String): Boolean = ChatFileParts.extension(name).lowercase() in setOf("md", "markdown", "mdx")

    /** Read in the app: Markdown, plain text and logs. */
    fun isText(name: String): Boolean =
        isMarkdown(name) || ChatFileParts.extension(name).lowercase() in setOf("txt", "text", "log")

    /** The computer's file a link names, or null: a file:// URL, or a path
     *  with no scheme (`/Users/me/a.md`, `C:\a\b.md`), a #L12 or ?query cut
     *  off. A folder (no extension) is not taken. */
    fun linkPath(link: String): String? {
        val s = link.trim().substringBefore('#').substringBefore('?')
        val scheme = Regex("^([A-Za-z][A-Za-z0-9+.-]*):").find(s)?.groupValues?.get(1)?.lowercase()
        if (scheme != null && scheme != "file" && scheme.length != 1) return null // C:/x reads as scheme "c"
        val path = AlmaApi.macFilePath(s) ?: return null
        val name = path.substringAfterLast('/').substringAfterLast('\\')
        return path.takeIf { ChatFileParts.extension(name).isNotEmpty() }
    }

    fun video(name: String, uri: Uri) {
        job?.cancel()
        shown = Video(name, uri)
    }

    /** A file already on the phone: a video or text in the app, anything
     *  else in the app that views its kind. */
    suspend fun show(context: Context, file: File) {
        when {
            ChatFileParts.isVideo(file.name, null) -> video(file.name, Uri.fromFile(file))
            isText(file.name) -> {
                val text = withContext(Dispatchers.IO) {
                    val bytes = file.inputStream().use { input ->
                        val buf = ByteArray(minOf(file.length(), TEXT_LIMIT.toLong()).toInt())
                        var n = 0
                        while (n < buf.size) {
                            val r = input.read(buf, n, buf.size - n)
                            if (r < 0) break
                            n += r
                        }
                        buf.copyOf(n)
                    }
                    String(bytes, Charsets.UTF_8)
                }
                shown = Text(file.name, text, isMarkdown(file.name))
            }
            else -> {
                shown = null
                HerdrSent.open(context, file)
            }
        }
    }

    /** Brings the linked file over and shows it. */
    fun openLink(context: Context, app: AppModel?, path: String) {
        val name = path.substringAfterLast('/').substringAfterLast('\\')
        Haptics.impact(Haptics.Impact.Light)
        job?.cancel()
        shown = Loading(name)
        val ctx = context.applicationContext
        job = scope.launch {
            try {
                val route = AlmaApi.backendImagePath(path) ?: throw ChatFileParts.Failure("Couldn't open")
                if (app?.backend == null) throw ChatFileParts.Failure("Not connected to your computer.")
                val item = SentDownloads.start(ctx, name, route, null, app)
                shown = Loading(name, item)
                val file = try {
                    item.end.await()
                } catch (e: CancellationException) {
                    // Closed before it was here: what came stays for the next time.
                    SentDownloads.pause(item)
                    throw e
                }
                show(ctx, file ?: throw ChatFileParts.Failure(item.error ?: "Couldn't open"))
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                shown = Failed(name, if (e is ChatFileParts.Failure) e.message ?: "Couldn't open" else ErrorText.of(e, "Couldn't open"))
            }
        }
    }

    fun close() {
        job?.cancel()
        shown = null
    }
}

/** What FileViewer has open, over everything, full screen: a file to read in
 *  the page's own window, a video in one of its own. */
@Composable
fun FileViewerHost() {
    val shown = FileViewer.shown ?: return
    if (shown !is FileViewer.Video) return FullScreenCover(true, FileViewer::close, inPage = true) { ReaderPage(shown) }
    Dialog(
        onDismissRequest = { FileViewer.close() },
        properties = DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false),
    ) {
        me.yetone.alma.design.FullRateWindow()
        BackHandler { FileViewer.close() }
        me.yetone.alma.design.AtTextSize { VideoPage(shown) }
    }
}

@Composable
private fun CloseButton(tint: Color, background: Color) {
    Box(
        Modifier
            .size(44.dp)
            .clip(CircleShape)
            .background(background)
            .testTag("fileviewer.close")
            .semantics { contentDescription = "Close" }
            .pressable { FileViewer.close() },
        contentAlignment = Alignment.Center,
    ) { Sym("xmark", 17.dp, tint) }
}

@Composable
private fun VideoPage(v: FileViewer.Video) {
    Box(Modifier.fillMaxSize().background(Color.Black).testTag("chat.video.fullscreen")) {
        AndroidView(
            factory = { ctx ->
                VideoView(ctx).apply {
                    val controls = MediaController(ctx)
                    controls.setAnchorView(this)
                    setMediaController(controls)
                    setOnPreparedListener { start(); controls.show(2500) }
                    setOnErrorListener { _, _, _ ->
                        Haptics.notify(Haptics.Notify.Error)
                        true
                    }
                    setVideoURI(v.uri)
                }
            },
            onRelease = { it.stopPlayback() },
            modifier = Modifier.align(Alignment.Center).fillMaxWidth(),
        )
        Box(Modifier.statusBarsPadding().padding(12.dp)) {
            CloseButton(Color.White, Color.White.copy(alpha = 0.16f))
        }
    }
}

@Composable
private fun ReaderPage(s: FileViewer.Shown) {
    me.yetone.alma.design.HidesWhatItCovers()
    Column(Modifier.fillMaxSize().background(Theme.Surface.background).testTag("fileviewer.reader")) {
        Row(
            Modifier.statusBarsPadding().fillMaxWidth().height(56.dp).padding(horizontal = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            CloseButton(Theme.Text.primary, Color.Transparent)
            T(
                s.name, IosFont.headline, Theme.Text.primary,
                Modifier.weight(1f).padding(end = 52.dp),
                maxLines = 1, overflow = TextOverflow.MiddleEllipsis, align = TextAlign.Center,
            )
        }
        Box(Modifier.weight(1f).fillMaxWidth()) {
            when (s) {
                is FileViewer.Text -> if (s.markdown) {
                    MarkdownDocument(
                        s.text,
                        contentPadding = PaddingValues(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, top = 12.dp, bottom = 24.dp),
                    )
                } else {
                    // As the Files tab and iOS show one: a row at a time, so a long
                    // log costs what is on screen, not the whole file laid out at once.
                    SourceView(s.text, "text")
                }
                is FileViewer.Failed -> T(
                    s.message, IosFont.callout, Theme.Text.secondary,
                    Modifier.align(Alignment.Center).padding(32.dp), align = TextAlign.Center,
                )
                else -> Column(
                    Modifier.align(Alignment.Center),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    Spinner()
                    (s as? FileViewer.Loading)?.coming?.progress?.let { T(it, IosFont.footnote.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary) }
                }
            }
        }
    }
}
