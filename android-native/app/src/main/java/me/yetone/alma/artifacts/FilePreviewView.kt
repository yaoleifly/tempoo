// One file from the workspace. Text gets line numbers and highlighting,
// Markdown renders like a message and HTML renders as a page (source one
// tap away for both), images open into
// the same lightbox as chat images, documents render from their bytes (PDF
// in place; Office and iWork in the app that opens them). Reloads itself
// when the Mac reports the file changed.

package me.yetone.alma.artifacts

import me.yetone.alma.design.lift
import me.yetone.alma.design.iosBottomSafeArea
import me.yetone.alma.design.iosBottomInset
import android.content.ActivityNotFoundException
import android.content.ClipData
import android.content.Context
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.Color as AndroidColor
import android.graphics.drawable.AnimatedImageDrawable
import android.graphics.pdf.PdfRenderer
import android.net.Uri
import android.os.ParcelFileDescriptor
import android.webkit.MimeTypeMap
import androidx.compose.animation.Crossfade
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.calculatePan
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.DisableSelection
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.layout
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.ClipEntry
import androidx.compose.ui.platform.Clipboard
import androidx.compose.ui.platform.LocalClipboard
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.dp
import androidx.core.content.FileProvider
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import me.yetone.alma.chat.LocalLightbox
import me.yetone.alma.design.BorderedButton
import me.yetone.alma.design.AlertButton
import me.yetone.alma.design.IosAlert
import me.yetone.alma.design.ContentUnavailable
import me.yetone.alma.design.UnavailableActionButton
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Motion
import me.yetone.alma.design.NavButtonGroup
import me.yetone.alma.design.NavGroupIcon
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.pressable
import me.yetone.alma.markdown.Highlighter
import me.yetone.alma.markdown.MarkdownDocument
import me.yetone.alma.markdown.expandTabs
import me.yetone.alma.networking.ApiError
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.Haptics
import java.io.File
import kotlin.math.ceil
import kotlin.math.max
import kotlinx.coroutines.flow.first
import me.yetone.alma.support.ImageCache
import me.yetone.alma.support.PlayingImage
import me.yetone.alma.support.movingPicture

@Composable
fun FilePreviewView(
    ws: WorkspaceModel,
    path: String,
    /** In the workspace sheet: an HTML page opens in the computer's browser. */
    onOpenInBrowser: (suspend (String) -> Unit)? = null,
) {
    val context = LocalContext.current
    val lightbox = LocalLightbox.current
    val scope = rememberCoroutineScope()

    var content by remember(path) { mutableStateOf<FileContent?>(null) }
    val picture = remember(path) { PictureFile() }
    /** The image's own bytes under its own name, for Share. */
    var imageFile by remember(path) { mutableStateOf<File?>(null) }
    /** A PDF or Office/iWork file, copied to a temp file under its own name.
     *  These were read through the text endpoint and showed as mojibake. */
    var document by remember(path) { mutableStateOf<File?>(null) }
    /** Bumped per load so a rewritten document re-renders at the same temp path. */
    var documentRevision by remember(path) { mutableIntStateOf(0) }
    var error by remember(path) { mutableStateOf<String?>(null) }
    var loading by remember(path) { mutableStateOf(true) }
    var showSource by remember(path) { mutableStateOf(false) }
    // HTML pages laid out as on a computer; kept, so every page opens the way it was last read (Discord: EC).
    var desktopSite by remember { mutableStateOf(Defaults.bool("filePreview.desktopSite")) }
    var copied by remember(path) { mutableStateOf(false) }
    /** A temp copy under the file's own name, so the share sheet can hand
     *  it to another app (e.g. a `.conf` straight into Surge). */
    var shareFile by remember(path) { mutableStateOf<File?>(null) }
    var openingInBrowser by remember(path) { mutableStateOf(false) }
    var browserError by remember(path) { mutableStateOf<String?>(null) }

    val name = path.substringAfterLast('/')
    val isImage = FileKind.isImage(name)
    val isMarkdown = FileKind.isMarkdown(name)
    /** A page or SVG the agent generated: shown rendered, like the desktop preview. */
    val isHTML = FileKind.isHTML(name)
    val isPage = FileKind.isPage(name)
    val isDocument = FileKind.isDocument(name) || FileKind.isBinary(name)

    suspend fun load(quiet: Boolean = false) {
        val api = ws.api
        val wid = ws.workspaceId
        val absolute = WorkspaceLinks.isAbsolute(path)
        if (api == null || (wid == null && !absolute)) {
            error = "No workspace."; loading = false; return
        }
        if (!quiet) loading = true
        try {
            when {
                isImage -> {
                    val data = api.anyFileBytes(wid, path, ws.cacheVersion(path))
                    if (!picture.open(data)) throw ApiError(0, "Not a readable image.")
                    imageFile = withContext(Dispatchers.IO) { runCatching { pictureCopy(context, path, data) }.getOrNull() }
                }
                isDocument -> {
                    val data = api.anyFileBytes(wid, path, ws.cacheVersion(path))
                    val file = withContext(Dispatchers.IO) { tempCopy(context, "documents", name, data) }
                    document = file
                    documentRevision += 1
                    shareFile = file
                }
                else -> {
                    val c = api.anyFileContent(wid, path)
                    if (FileKind.looksBinary(c.content)) {
                        // Bytes under a name we don't know: hand them on whole.
                        val data = api.anyFileBytes(wid, path, ws.cacheVersion(path))
                        val file = withContext(Dispatchers.IO) { tempCopy(context, "documents", name, data) }
                        content = null
                        document = file
                        documentRevision += 1
                        shareFile = file
                        error = null
                        loading = false
                        return
                    }
                    content = c
                    shareFile = if (c.tooLarge || c.truncated) null else withContext(Dispatchers.IO) {
                        // No share button rather than a broken one; copy still works.
                        runCatching { tempCopy(context, "share", name, c.content.toByteArray(Charsets.UTF_8)) }.getOrNull()
                    }
                }
            }
            error = null
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            if (!quiet) error = me.yetone.alma.support.ErrorText.of(e, e.toString())
        }
        loading = false
    }

    // Keyed on the binding too: a file opened before the sheet's workspace
    // is bound (a link tapped right after entering the thread) loads once it is.
    LaunchedEffect(path, ws.workspaceId, ws.api) { load() }
    val version = ws.fileVersions[path]
    var seenVersion by remember(path) { mutableStateOf(version) }
    LaunchedEffect(version) {
        if (version != seenVersion) {
            seenVersion = version
            load(quiet = true)
        }
    }

    browserError?.let { msg ->
        IosAlert(
            "Couldn't open in the browser", msg,
            listOf(AlertButton("OK", AlertButton.Role.Cancel)), onDismiss = { browserError = null },
        )
    }

    WorkspacePage(
        name,
        trailing = {
            val c = content
            val img = picture.shown
            val showsMarkdownToggle = (isMarkdown || isPage) && c != null
            val showsShare = shareFile != null && (c?.tooLarge == false || document != null)
            val showsCopy = c != null && !c.tooLarge
            val showsImageShare = !showsCopy && img != null && imageFile != null
            val showsBrowser = onOpenInBrowser != null && isHTML && c != null
            val showsDesktop = isHTML && c != null && !showSource
            if (showsDesktop || showsBrowser || showsMarkdownToggle || showsShare || showsCopy || showsImageShare) {
                NavButtonGroup {
                    if (showsDesktop) {
                        NavGroupIcon(if (desktopSite) "iphone" else "desktopcomputer", contentDescription = if (desktopSite) "Mobile Layout" else "Desktop Layout") {
                            Haptics.selection()
                            desktopSite = !desktopSite
                            Defaults.set("filePreview.desktopSite", desktopSite)
                        }
                    }
                    if (showsBrowser && onOpenInBrowser != null) {
                        NavGroupIcon("safari", enabled = !openingInBrowser, contentDescription = "Open in built-in browser") {
                            Haptics.selection()
                            openingInBrowser = true
                            scope.launch {
                                try {
                                    onOpenInBrowser(path)
                                } catch (e: CancellationException) {
                                    throw e
                                } catch (e: Throwable) {
                                    browserError = me.yetone.alma.support.ErrorText.of(e, e.toString())
                                } finally {
                                    openingInBrowser = false
                                }
                            }
                        }
                    }
                    if (showsMarkdownToggle) {
                        NavGroupIcon(
                            if (!showSource) "chevron.left.forwardslash.chevron.right" else if (isHTML) "globe" else if (isPage) "photo" else "doc.richtext",
                            contentDescription = if (showSource) (if (isPage) "Show page" else "Show rendered") else "Show source",
                        ) {
                            Haptics.selection()
                            showSource = !showSource
                        }
                    }
                    if (showsShare) {
                        NavGroupIcon("square.and.arrow.up", contentDescription = "Share file") {
                            shareFile?.let { share(context, it) }
                        }
                    }
                    if (showsCopy && c != null) {
                        Crossfade(copied, label = "copied") { done ->
                            NavGroupIcon(if (done) "checkmark" else "doc.on.doc", contentDescription = "Copy contents") {
                                Pasteboard.string = c.content
                                Haptics.impact(Haptics.Impact.Light)
                                copied = true
                                scope.launch { delay(1200); copied = false }
                            }
                        }
                    } else if (showsImageShare) {
                        NavGroupIcon("square.and.arrow.up", contentDescription = "Share") {
                            imageFile?.let { share(context, it) }
                        }
                    }
                }
            }
        },
        still = error != null && content == null && picture.shown == null && document == null,
    ) {
        Box(Modifier.fillMaxSize().onSizeChanged { picture.room = it }.background(Theme.Surface.background)) {
            val c = content
            val img = picture.shown
            val doc = document
            val err = error
            when {
                loading && c == null && img == null && doc == null ->
                    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { Spinner() }
                err != null -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                    ContentUnavailable("Couldn't open", "doc.questionmark", err) {
                        UnavailableActionButton("Try Again") { scope.launch { load() } }
                    }
                }
                img != null -> PicturePage(picture, img, name, imageFile) { lightbox?.show(img, path, file = imageFile) }
                doc != null -> key(documentRevision) {
                    if (FileKind.isPDF(name)) PDFDocumentView(doc) else OfficeDocumentView(doc, name)
                }
                c != null -> when {
                    // The page reads its own bytes (whole, with its assets),
                    // so a file too large for the text preview still renders.
                    isPage && !showSource -> HtmlDocumentView(ws, path, version ?: 0, desktop = desktopSite && isHTML)
                    c.tooLarge -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        ContentUnavailable("Too large to preview", "doc.zipper", me.yetone.alma.support.ByteCount.file(c.size.toLong()))
                    }
                    else -> Crossfade(isMarkdown && !showSource, animationSpec = Motion.snappy(), label = "markdown") { rendered ->
                        if (rendered) {
                            MarkdownDocument(
                                c.content,
                                contentPadding = PaddingValues(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, top = 16.5.dp, bottom = 12.dp + iosBottomInset),
                            )
                        } else {
                            SourceView(c.content, c.language, c.truncated)
                        }
                    }
                }
            }
        }
    }
}

/**
 * A picture opened from its file, with the pixels its page shows. A camera's
 * photo is 48 MB unpacked whole and its page shows 3 of them; past 100 MB
 * Android draws no picture at all, and ended the app over it.
 */
@Stable
internal class PictureFile {
    var shown by mutableStateOf<Bitmap?>(null); private set
    /** The same playing, when it is a picture that moves (a GIF). */
    var moving by mutableStateOf<AnimatedImageDrawable?>(null); private set
    /** The page's own size, once it has one. */
    var room by mutableStateOf(IntSize.Zero)

    /** False when [data] is no picture. */
    suspend fun open(data: ByteArray): Boolean {
        val box = snapshotFlow { room }.first { it.width > 0 && it.height > 0 }
        shown = withContext(Dispatchers.Default) { ImageCache.decodePage(data, box.width, box.height, 1f, null) } ?: return false
        moving = movingPicture(data)
        return true
    }

    /** The page has grown (the phone was turned, the sheet pulled wide): more of what [file] has. */
    suspend fun fill(file: File) {
        val box = room
        ImageCache.page("", null, box.width, box.height, have = shown, file = file)?.let { shown = it }
    }
}

@Composable
internal fun PicturePage(picture: PictureFile, img: Bitmap, name: String, file: File?, onOpen: () -> Unit) {
    LaunchedEffect(picture.room, file) { if (file != null) picture.fill(file) }
    BoxWithConstraints(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
        PlayingImage(
            img, picture.moving, name,
            modifier = Modifier
                .sizeIn(maxWidth = maxWidth - Theme.Spacing.gutter * 2, maxHeight = maxHeight - 32.dp)
                .aspectRatio(img.width.toFloat() / max(1, img.height))
                .clip(RoundedCornerShape(12.dp))
                .pressable(onClick = onOpen),
        )
    }
}

/** The picture under its own name, to share and to zoom in to; one of the
 *  same name from another folder doesn't take its place. */
internal fun pictureCopy(context: Context, path: String, data: ByteArray): File {
    val yesterday = System.currentTimeMillis() - 24 * 3600_000L
    File(context.cacheDir, "pictures").listFiles()?.forEach { if (it.lastModified() < yesterday) it.deleteRecursively() }
    return tempCopy(context, "pictures/" + Integer.toHexString(path.hashCode()), path.substringAfterLast('/'), data)
}

/** The bytes under the file's own name: the renderer picks by extension,
 *  and the share sheet reuses the copy. */
private fun tempCopy(context: Context, folder: String, name: String, data: ByteArray): File {
    val dir = File(context.cacheDir, folder)
    dir.mkdirs()
    val file = File(dir, name)
    val tmp = File(dir, ".$name.tmp")
    tmp.writeBytes(data)
    if (!tmp.renameTo(file)) {
        file.writeBytes(data)
        tmp.delete()
    }
    return file
}

private fun fileUri(context: Context, file: File): Uri =
    FileProvider.getUriForFile(context, "${context.packageName}.files", file)

private fun mimeType(name: String): String =
    MimeTypeMap.getSingleton().getMimeTypeFromExtension(FileKind.pathExtension(name).lowercase())
        ?: if (FileKind.isImage(name)) "image/*" else "application/octet-stream"

/** `ShareLink(item: url)`: the share sheet with the file under its own name. */
private fun share(context: Context, file: File) {
    val uri = fileUri(context, file)
    val send = Intent(Intent.ACTION_SEND).apply {
        type = mimeType(file.name)
        putExtra(Intent.EXTRA_STREAM, uri)
        clipData = android.content.ClipData.newRawUri(file.name, uri)
        addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
    }
    context.startActivity(Intent.createChooser(send, null).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
}

// MARK: - Source

/**
 * Monospaced source with a line-number gutter. Long lines wrap at the
 * screen's edge onto rows with an empty gutter, so a phone reads a log or a
 * Chinese note without scrolling sideways (X: @LinChristi58144: "版面溢出，
 * 需要左右滑动"). Rows are built lazily, [SourceBlock.ROWS] to a text, so a
 * big file with a long line (a Surge config's base64 cert) never grows one
 * text past what the renderer will draw, and a flick through a log makes one
 * text for eight rows instead of eight.
 */
@Composable
fun SourceView(text: String, language: String, truncated: Boolean = false) {
    val dark = LocalDark.current
    val font = IosFont.code
    val measurer = rememberTextMeasurer()
    val density = LocalDensity.current
    val cw = remember(font, density) { with(density) { measurer.measure("0", font).size.width.toDp() } }
    // How many code columns a CJK character takes in this font (the
    // fallback font draws it narrower than two).
    val wide = remember(font, density) {
        val zero = measurer.measure("0000000000", font).size.width.toFloat()
        if (zero > 0) measurer.measure("中中中中中中中中中中", font).size.width / zero else 2f
    }
    val lineCount = remember(text) { text.count { it == '\n' } + 1 }
    val gutter = cw * max(lineCount.toString().length, 2)
    val bottomInset = iosBottomInset
    BoxWithConstraints(Modifier.fillMaxSize()) {
        // The columns a row holds at this width.
        val columns = max(20f, (maxWidth - gutter - 12.dp - Theme.Spacing.gutter * 2 - 2.dp) / cw)
        var blocks by remember { mutableStateOf<List<SourceBlock>>(emptyList()) }
        LaunchedEffect(text, language, dark, columns, wide) {
            blocks = withContext(Dispatchers.Default) { buildSourceBlocks(text, language, dark, columns, wide) }
        }
        val system = LocalClipboard.current
        val clipboard = remember(system) { SourceClipboard(system) }
        CompositionLocalProvider(LocalClipboard provides clipboard) { SelectionContainer {
            LazyColumn(
                Modifier.fillMaxSize(),
                contentPadding = PaddingValues(
                    start = Theme.Spacing.gutter, end = Theme.Spacing.gutter,
                    top = 12.dp, bottom = 12.dp + bottomInset,
                ),
            ) {
                items(blocks, key = { it.id }) { block ->
                    Row {
                        // Not part of what is copied.
                        DisableSelection {
                            Text(
                                block.numbers, Modifier.width(gutter).fitRows(font.lineHeight, block.rows),
                                color = Sys.tertiaryLabel, style = font, textAlign = TextAlign.End, softWrap = false,
                            )
                        }
                        Spacer(Modifier.width(12.dp))
                        Text(block.text, Modifier.fitRows(font.lineHeight, block.rows), style = font, softWrap = false)
                    }
                }
                if (truncated) {
                    item(key = "truncated") {
                        T(
                            "Truncated — the file is longer than this preview.", IosFont.caption, Sys.secondaryLabel,
                            Modifier.padding(top = 12.dp),
                        )
                    }
                }
            }
        } }
    }
}

/** A text of [rows] rows, as tall as its rows: Compose won't shrink one below
 *  JetBrains Mono's taller natural extent, and rounds a row's pitch up. */
internal fun Modifier.fitRows(lineHeight: TextUnit, rows: Int) = layout { measurable, constraints ->
    val p = measurable.measure(constraints)
    val height = rows * ceil(lineHeight.toPx()).toInt()
    layout(p.width, height) { p.place(0, (height - p.height) / 2) }
}

/** A few rows shown as one text, their numbers as another: a row that goes on from the one above has none. */
internal class SourceBlock(val id: Int, val rows: Int, val numbers: String, val text: AnnotatedString) {
    companion object {
        const val ROWS = 8
        // Invisible marks for what a copy needs to know and a row doesn't show.
        /** After a row the screen's edge cut: the line goes on. */
        const val WRAP = '\u2063'
        /** After a block's last row, when the line ends there. */
        const val LINE = '\u2064'
        /** After a table's cell that isn't its row's last. */
        const val CELL = '\u2062'

        /** The file's own lines out of rows picked from blocks: a selection joins its texts with nothing between. */
        fun copied(rows: String): String =
            (if (rows.endsWith(LINE) || rows.endsWith(CELL)) rows.dropLast(1) else rows).replace("$WRAP\n", "").replace("$WRAP", "").replace(LINE, '\n').replace(CELL, '\t')
    }
}

/** What a selection in [SourceView] copies: the file's lines, not the screen's rows. */
internal class SourceClipboard(private val system: Clipboard) : Clipboard by system {
    override suspend fun setClipEntry(clipEntry: ClipEntry?) {
        val text = clipEntry?.clipData?.takeIf { it.itemCount > 0 }?.getItemAt(0)?.text ?: return system.setClipEntry(clipEntry)
        system.setClipEntry(ClipEntry(ClipData.newPlainText("text", SourceBlock.copied(text.toString()))))
    }
}

internal fun buildSourceBlocks(text: String, language: String, dark: Boolean, columns: Float, wide: Float): List<SourceBlock> {
    val expanded = expandTabs(text)
    val attr = if (expanded.length > 40_000) AnnotatedString(expanded) else Highlighter.attributed(expanded, language, dark)
    val blocks = ArrayList<SourceBlock>()
    val chars = attr.text
    var number = 0
    var rows = 0
    var numbers = StringBuilder()
    var body = AnnotatedString.Builder()
    fun close(mark: Char? = null) {
        if (rows == 0) return
        mark?.let(body::append)
        blocks.add(SourceBlock(blocks.size, rows, numbers.toString(), body.toAnnotatedString()))
        rows = 0; numbers = StringBuilder(); body = AnnotatedString.Builder()
    }
    fun emit(start: Int, end: Int) {
        number += 1
        var s = start
        for (e in SourceWrap.breaks(chars, start, end, columns, wide)) {
            if (rows > 0) { numbers.append('\n'); body.append('\n') }
            if (s == start) numbers.append(number)
            body.append(attr, s, e)
            s = e
            val mark = if (e < end) SourceBlock.WRAP else SourceBlock.LINE
            if (++rows == SourceBlock.ROWS) close(mark) else if (e < end) body.append(mark)
        }
    }
    var lineStart = 0
    for (i in chars.indices) {
        if (chars[i] == '\n') {
            val end = if (i > lineStart && chars[i - 1] == '\r') i - 1 else i
            emit(lineStart, end)
            lineStart = i + 1
        }
    }
    if (lineStart < chars.length || number == 0) emit(lineStart, chars.length)
    close()
    return blocks
}

/** Where a source line breaks into rows `columns` code cells wide. */
internal object SourceWrap {
    /**
     * The end of each row of `text[start, end)`: an empty line is one row; a
     * break prefers the last space in the row's final quarter, so words stay
     * whole, a space at the break stays at the row's end rather than starting
     * the next one, and a surrogate pair is never split. A wide character
     * (CJK, fullwidth, emoji) takes `wide` cells.
     */
    fun breaks(text: CharSequence, start: Int, end: Int, columns: Float, wide: Float = 2f): List<Int> {
        if (end <= start) return listOf(end)
        val out = ArrayList<Int>()
        var s = start
        while (s < end) {
            var i = s
            var used = 0f
            var space = -1
            var spaceAt = 0f
            while (i < end) {
                val cp = Character.codePointAt(text, i)
                val w = if (isWide(cp)) wide else 1f
                if (used + w > columns + 0.01f && i > s) break
                used += w
                i += Character.charCount(cp)
                if (cp == ' '.code) { space = i; spaceAt = used }
            }
            val e = when {
                i >= end -> i
                text[i] == ' ' -> i + 1
                space > s && used - spaceAt <= columns / 4 -> space
                // A row never starts with a closing mark ("，" "。" ")"): the
                // character before it goes down with it.
                text[i] in CLOSING && i - 1 > s && !Character.isLowSurrogate(text[i - 1]) -> i - 1
                else -> i
            }
            out.add(e)
            s = e
        }
        return out
    }

    private const val CLOSING = "，。、；：！？）」』】》〉…,.;:!?)]}"

    /** CJK, fullwidth forms and emoji: drawn about twice a code column wide. */
    fun isWide(cp: Int): Boolean = cp >= 0x1100 && (
        cp in 0x1100..0x115F || cp in 0x2E80..0xA4CF || cp in 0xAC00..0xD7A3 ||
            cp in 0xF900..0xFAFF || cp in 0xFE30..0xFE4F || cp in 0xFF00..0xFF60 ||
            cp in 0xFFE0..0xFFE6 || cp in 0x1F300..0x1F64F || cp in 0x1F900..0x1F9FF ||
            cp in 0x20000..0x3FFFD
        )
}

// MARK: - Documents

/** A PDF from the workspace, paged continuously and zoomable. */
@Composable
private fun PDFDocumentView(file: File) {
    val renderer = remember(file) {
        try {
            val fd = ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY)
            fd to PdfRenderer(fd)
        } catch (_: Throwable) {
            null
        }
    }
    DisposableEffect(renderer) {
        onDispose {
            renderer?.let { (fd, r) ->
                synchronized(r) { r.close() }
                fd.close()
            }
        }
    }
    if (renderer == null) {
        Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            ContentUnavailable("Couldn't open", "doc.questionmark", "Not a readable PDF.")
        }
        return
    }
    val pdf = renderer.second
    val pageSizes = remember(pdf) {
        synchronized(pdf) {
            (0 until pdf.pageCount).map { i -> pdf.openPage(i).use { it.width to it.height } }
        }
    }
    var scale by remember { mutableFloatStateOf(1f) }
    var panX by remember { mutableFloatStateOf(0f) }
    BoxWithConstraints(
        Modifier.fillMaxSize().background(Sys.secondarySystemBackground)
            .pointerInput(Unit) {
                // Pinch zooms (and a zoomed page pans sideways); one finger
                // still scrolls the pages.
                awaitEachGesture {
                    awaitFirstDown(requireUnconsumed = false)
                    do {
                        val event = awaitPointerEvent()
                        val fingers = event.changes.count { it.pressed }
                        if (fingers >= 2) {
                            scale = (scale * event.calculateZoom()).coerceIn(1f, 5f)
                            val limit = size.width * (scale - 1f) / 2f
                            panX = (panX + event.calculatePan().x).coerceIn(-limit, limit)
                            event.changes.forEach { it.consume() }
                        } else if (scale > 1f) {
                            val limit = size.width * (scale - 1f) / 2f
                            panX = (panX + event.calculatePan().x).coerceIn(-limit, limit)
                        }
                    } while (event.changes.any { it.pressed })
                }
            },
    ) {
        val pageWidthPx = with(LocalDensity.current) { maxWidth.toPx() }.toInt().coerceAtLeast(1)
        LazyColumn(
            Modifier.fillMaxSize().graphicsLayer {
                scaleX = scale
                scaleY = scale
                translationX = panX
                transformOrigin = androidx.compose.ui.graphics.TransformOrigin(0.5f, 0f)
            },
            contentPadding = PaddingValues(
                top = 8.dp,
                bottom = 8.dp + iosBottomInset,
            ),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            items(pageSizes.size) { i ->
                val (w, h) = pageSizes[i]
                var bitmap by remember(pdf, i) { mutableStateOf<Bitmap?>(null) }
                LaunchedEffect(pdf, i, pageWidthPx) {
                    bitmap = withContext(Dispatchers.IO) {
                        try {
                            synchronized(pdf) {
                                pdf.openPage(i).use { page ->
                                    val bw = pageWidthPx * 2
                                    val bh = (bw.toFloat() * page.height / page.width).toInt().coerceAtLeast(1)
                                    val bmp = Bitmap.createBitmap(bw, bh, Bitmap.Config.ARGB_8888)
                                    bmp.eraseColor(AndroidColor.WHITE)
                                    page.render(bmp, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY)
                                    bmp
                                }
                            }
                        } catch (_: Throwable) {
                            null
                        }
                    }
                }
                Box(
                    Modifier.fillMaxWidth().aspectRatio(w.toFloat() / max(1, h))
                        .lift(2.dp, RoundedCornerShape(0.dp)).background(Color.White),
                ) {
                    bitmap?.let { Image(it.asImageBitmap(), contentDescription = "Page ${i + 1}", Modifier.fillMaxSize(), contentScale = ContentScale.FillBounds) }
                }
            }
        }
    }
}

/**
 * Office and iWork documents. Android has no built-in renderer for them
 * (iOS renders them through WebKit), so the page names the document and
 * hands it to the app on the phone that opens that kind of file.
 */
@Composable
private fun OfficeDocumentView(file: File, name: String) {
    val context = LocalContext.current
    var noApp by remember(file) { mutableStateOf(false) }
    Box(Modifier.fillMaxSize().background(Sys.secondarySystemBackground), contentAlignment = Alignment.Center) {
        ContentUnavailable(
            name, FileKind.of(name, false).symbol,
            if (noApp) "No app on this phone opens this kind of document. Share it to one that can."
            else me.yetone.alma.support.ByteCount.file(file.length()),
        ) {
            Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                BorderedButton("Open") {
                    val uri = fileUri(context, file)
                    val view = Intent(Intent.ACTION_VIEW).apply {
                        setDataAndType(uri, mimeType(name))
                        addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
                    }
                    try {
                        context.startActivity(view)
                    } catch (_: ActivityNotFoundException) {
                        noApp = true
                    }
                }
                BorderedButton("Share") { share(context, file) }
            }
        }
    }
}
