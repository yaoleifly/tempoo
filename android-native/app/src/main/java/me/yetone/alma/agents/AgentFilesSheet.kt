// The folder an agent works in, browsed from the phone: read-only, through
// the same Files rows and preview as a chat's project. The computer serves
// only what is inside the pane's working directory.
// Port of Agents/AgentFilesSheet.swift.

package me.yetone.alma.agents

import androidx.compose.animation.Crossfade
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import java.io.File
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import me.yetone.alma.artifacts.FileContent
import me.yetone.alma.artifacts.FileKind
import me.yetone.alma.artifacts.FileNode
import me.yetone.alma.artifacts.FileRow
import me.yetone.alma.artifacts.FileRowSkeleton
import me.yetone.alma.artifacts.PictureFile
import me.yetone.alma.artifacts.PicturePage
import me.yetone.alma.artifacts.SourceView
import me.yetone.alma.artifacts.pictureCopy
import me.yetone.alma.chat.ImageLightboxView
import me.yetone.alma.chat.Lightbox
import me.yetone.alma.chat.LocalLightbox
import me.yetone.alma.design.BorderedButton
import me.yetone.alma.design.ContentUnavailable
import me.yetone.alma.design.UnavailableActionButton
import me.yetone.alma.design.Disclosure
import me.yetone.alma.design.FullScreenCover
import me.yetone.alma.design.IosMenu
import me.yetone.alma.design.ListSeparator
import me.yetone.alma.design.LocalNav
import me.yetone.alma.design.MenuItem
import me.yetone.alma.design.Motion
import me.yetone.alma.design.NavBar
import me.yetone.alma.design.NavButtonGroup
import me.yetone.alma.design.NavCircleButton
import me.yetone.alma.design.NavGroupIcon
import me.yetone.alma.design.NavPath
import me.yetone.alma.design.NavStack
import me.yetone.alma.design.NavTextButton
import me.yetone.alma.design.NavTitle
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.Theme
import me.yetone.alma.design.iosBottomInset
import me.yetone.alma.design.pressableRow
import me.yetone.alma.markdown.MarkdownDocument
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.Haptics

class AgentFilesModel(val paneID: String, private val backend: Backend) {
    var files by mutableStateOf<List<FileNode>>(emptyList()); private set
    var filesLoaded by mutableStateOf(false); private set
    var filesError by mutableStateOf<String?>(null); private set

    var showHidden by mutableStateOf(Defaults.bool("agentFiles.showHidden")); private set

    suspend fun setShowHidden(on: Boolean) {
        if (on == showHidden) return
        showHidden = on
        Defaults.set("agentFiles.showHidden", on)
        loadFiles()
    }

    private fun path(endpoint: String, vararg items: Pair<String, String>): String =
        endpoint + "?pane=" + queryEncode(paneID) + items.joinToString("") { "&${it.first}=${queryEncode(it.second)}" }

    /** An older Alma on the computer has no such route: its catch-all
     *  answers 404 "Route not found". */
    private fun checked(r: HttpResponse): HttpResponse {
        if (r.isOK) return r
        if (r.status == 404 && (r.json?.get("error")?.string ?: "Route not found") == "Route not found") {
            throw AgentError("Update Alma on your computer to browse an agent's files.")
        }
        throw AgentError(r.json?.get("error")?.string ?: "HTTP ${r.status}")
    }

    /** The computer lists one folder at a time, each read as it opens:
     *  the whole tree in one answer (up to 20,000 entries) froze a phone on
     *  a big workspace (Discord: xsw). An older Alma sends the whole tree,
     *  and then [files] holds it all. */
    var lazy by mutableStateOf(false); private set
    /** Each opened folder's entries, by path, while [lazy]. */
    private val folders = androidx.compose.runtime.mutableStateMapOf<String, List<FileNode>>()
    private val folderErrors = androidx.compose.runtime.mutableStateMapOf<String, String>()
    /** Bumped on each fresh read of the top, which drops every folder read. */
    var generation by mutableStateOf(0); private set

    private suspend fun list(dir: String): Pair<List<FileNode>, Boolean> {
        val r = checked(backend.get(path("/api/herdr/files", "showHiddenFiles" to showHidden.toString(), "dir" to dir)))
        val json = r.json
        val list = json?.get("files")?.array ?: throw AgentError("Bad file list payload (${r.body.size} bytes)")
        return FileNode.sorted(list.mapNotNull { FileNode.from(it) }) to (json?.get("dir")?.string != null)
    }

    suspend fun loadFiles() {
        try {
            val (top, oneLevel) = list("")
            files = top
            lazy = oneLevel
            folders.clear()
            folderErrors.clear()
            generation++
            filesError = null
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            if (files.isEmpty()) filesError = me.yetone.alma.support.ErrorText.of(e, e.toString())
        }
        filesLoaded = true
    }

    /** Reads [folder]'s entries unless they're already here. */
    suspend fun loadFolder(folder: String) {
        if (!lazy || folder.isEmpty() || folders.containsKey(folder)) return
        val asOf = generation
        try {
            val (nodes, _) = list(folder)
            if (asOf == generation) {
                folders[folder] = nodes
                folderErrors.remove(folder)
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            if (asOf == generation) folderErrors[folder] = me.yetone.alma.support.ErrorText.of(e, e.toString())
        }
    }

    /** Whether [folder]'s entries are here to show. */
    fun folderLoaded(folder: String?): Boolean =
        filesLoaded && (folder.isNullOrEmpty() || !lazy || folders.containsKey(folder) || folderErrors.containsKey(folder))

    fun folderError(folder: String?): String? =
        if (folder.isNullOrEmpty()) filesError else folderErrors[folder]

    /** Drops [folder]'s error so it is read again. */
    fun retryFolder(folder: String) { folderErrors.remove(folder) }

    fun children(of: String?): List<FileNode> = when {
        of.isNullOrEmpty() -> files
        lazy -> folders[of] ?: emptyList()
        else -> FileNode.find(of, files)?.children ?: emptyList()
    }

    suspend fun fileContent(file: String): FileContent {
        val r = checked(backend.get(path("/api/herdr/files/content", "path" to file, "maxBytes" to "400000")))
        return FileContent.from(r.json ?: throw AgentError("Bad file payload"))
    }

    suspend fun fileBytes(file: String): ByteArray =
        checked(backend.get(path("/api/herdr/files/binary", "path" to file))).body
}

/** A pushed page: the inline bar with a back button over its content. */
@Composable
internal fun AgentFilesPage(
    title: String,
    trailing: @Composable androidx.compose.foundation.layout.RowScope.() -> Unit = {},
    content: @Composable () -> Unit,
) {
    val nav = LocalNav.current
    Column(Modifier.fillMaxSize().background(Theme.Surface.background)) {
        NavBar(
            title = { NavTitle(title) },
            leading = { if (nav != null) NavCircleButton("chevron.left", "Back") { nav.pop() } },
            trailing = trailing,
        )
        content()
    }
}

@Composable
internal fun AgentFolderBody(model: AgentFilesModel, folder: String?) {
    val nav = LocalNav.current
    val scope = rememberCoroutineScope()
    val context = LocalContext.current
    val toChat = LocalHerdrFileQuote.current
    val nodes = model.children(folder)
    /** The row whose long-press menu is open. */
    var menuFor by remember { mutableStateOf<String?>(null) }
    var exporting by remember { mutableStateOf(false) }
    var exportError by remember { mutableStateOf<String?>(null) }
    fun export(n: FileNode, share: Boolean) {
        if (exporting) return
        exporting = true
        scope.launch {
            try {
                val file = AgentFileExport.save(context, model, n.path)
                if (share) AgentFileExport.share(context, file) else {
                    AgentFileExport.copy(context, file)
                    Haptics.impact(Haptics.Impact.Light)
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                exportError = me.yetone.alma.support.ErrorText.of(e, e.toString())
            } finally {
                exporting = false
            }
        }
    }
    exportError?.let { message ->
        me.yetone.alma.design.IosAlert(
            "Couldn't get the files", message,
            listOf(me.yetone.alma.design.AlertButton("OK", me.yetone.alma.design.AlertButton.Role.Cancel)),
            onDismiss = { exportError = null },
        )
    }
    // A folder's entries are read as it opens, and again after a fresh
    // read of the top (pull to refresh, hidden files shown or not).
    val error = model.folderError(folder)
    LaunchedEffect(folder, model.lazy, model.generation, error) {
        if (folder != null && error == null) model.loadFolder(folder)
    }
    Box(Modifier.fillMaxSize().background(Theme.Surface.background)) {
        when {
            !model.folderLoaded(folder) -> Column(Modifier.fillMaxSize()) { repeat(8) { FileRowSkeleton() } }
            error != null -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                ContentUnavailable("Couldn't load files", "exclamationmark.triangle", error) {
                    BorderedButton("Try Again") {
                        if (folder.isNullOrEmpty()) scope.launch { model.loadFiles() } else model.retryFolder(folder)
                    }
                }
            }
            nodes.isEmpty() -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                ContentUnavailable("Empty folder", "folder", "Nothing here yet.")
            }
            else -> LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = iosBottomInset)) {
                items(nodes, key = { it.id }) { n ->
                    // iOS's row contextMenu: Add to Chat where the pane has a
                    // chat to take it, Copy and Share for a file.
                    val menu = buildList {
                        if (toChat != null) add(MenuItem("Add to Chat", "at") { toChat(AgentFileQuote.mention(n.path, n.isDirectory)) })
                        if (!n.isDirectory) {
                            add(MenuItem("Copy", "doc.on.doc", enabled = !exporting) { export(n, share = false) })
                            add(MenuItem("Share", "square.and.arrow.up", enabled = !exporting) { export(n, share = true) })
                        }
                    }
                    Box {
                        Row(
                            Modifier.fillMaxWidth()
                                .pressableRow(onLongClick = if (menu.isEmpty()) null else ({
                                    Haptics.impact(Haptics.Impact.Medium)
                                    menuFor = n.path
                                })) { nav?.push((if (n.isDirectory) "folder:" else "file:") + n.path) }
                                .padding(horizontal = Theme.Spacing.gutter),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Box(Modifier.weight(1f)) { FileRow(n) }
                            Disclosure()
                        }
                        IosMenu(menuFor == n.path, { menuFor = null }, menu)
                    }
                    ListSeparator(Modifier.padding(start = Theme.Spacing.gutter + 40.dp, end = Theme.Spacing.gutter))
                }
            }
        }
    }
}

/** One file, read-only: source, rendered Markdown, or an image. */
@Composable
internal fun AgentFilePreview(model: AgentFilesModel, path: String, onQuote: (String, String) -> Unit) {
    val fileQuote = LocalHerdrFileQuote.current
    val context = LocalContext.current
    val lightbox = LocalLightbox.current
    val scope = rememberCoroutineScope()
    val name = path.substringAfterLast('/')
    val isImage = FileKind.isImage(name)
    val isMarkdown = FileKind.isMarkdown(name)

    var content by remember(path) { mutableStateOf<FileContent?>(null) }
    val picture = remember(path) { PictureFile() }
    var imageFile by remember(path) { mutableStateOf<File?>(null) }
    var error by remember(path) { mutableStateOf<String?>(null) }
    var loading by remember(path) { mutableStateOf(true) }
    var showSource by remember(path) { mutableStateOf(false) }

    suspend fun load() {
        loading = true
        try {
            if (isImage) {
                val data = model.fileBytes(path)
                if (!picture.open(data)) throw AgentError("Not a readable image.")
                // What the full-screen viewer zooms in to.
                imageFile = withContext(Dispatchers.IO) { runCatching { pictureCopy(context, path, data) }.getOrNull() }
            } else {
                content = model.fileContent(path)
            }
            error = null
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            error = me.yetone.alma.support.ErrorText.of(e, e.toString())
        }
        loading = false
    }
    LaunchedEffect(path) { load() }

    AgentFilesPage(
        name,
        trailing = {
            val c = content
            // In an agent's Files: a passage of this file for the agent's
            // composer, picked on the next page.
            if (fileQuote != null && c != null && !c.tooLarge && c.content.isNotEmpty()) {
                NavButtonGroup {
                    NavGroupIcon("text.quote", contentDescription = "Quote selection") {
                        Haptics.selection()
                        onQuote(path, c.content)
                    }
                }
            }
            if (isMarkdown && content != null) {
                NavButtonGroup {
                    NavGroupIcon(
                        if (showSource) "doc.richtext" else "chevron.left.forwardslash.chevron.right",
                        contentDescription = if (showSource) "Show rendered" else "Show source",
                    ) {
                        Haptics.selection()
                        showSource = !showSource
                    }
                }
            }
        },
    ) {
        Box(Modifier.fillMaxSize().onSizeChanged { picture.room = it }.background(Theme.Surface.background)) {
            val c = content
            val img = picture.shown
            val err = error
            when {
                loading && c == null && img == null -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { Spinner() }
                err != null -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                    ContentUnavailable("Couldn't open", "doc.questionmark", err) {
                        UnavailableActionButton("Try Again") { scope.launch { load() } }
                    }
                }
                img != null -> PicturePage(picture, img, name, imageFile) { lightbox?.show(img, path, file = imageFile) }
                c != null -> when {
                    c.tooLarge -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        ContentUnavailable("Too large to preview", "doc.zipper", me.yetone.alma.support.ByteCount.file(c.size.toLong()))
                    }
                    else -> Crossfade(isMarkdown && !showSource, animationSpec = Motion.snappy(), label = "markdown") { rendered ->
                        if (rendered) {
                            MarkdownDocument(
                                c.content,
                                contentPadding = PaddingValues(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, top = 12.dp, bottom = 12.dp + iosBottomInset),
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

/** A file of the agent's folder handed to other apps: a temp copy under its
 *  own name, where the FileProvider serves it (xml/workspace_file_paths). */
internal object AgentFileExport {
    suspend fun save(context: android.content.Context, model: AgentFilesModel, path: String): java.io.File {
        val bytes = model.fileBytes(path)
        return withContext(Dispatchers.IO) {
            val dir = java.io.File(context.cacheDir, "share/agent/" + Integer.toHexString((model.paneID + "/" + path).hashCode()))
            dir.mkdirs()
            val file = java.io.File(dir, path.substringAfterLast('/'))
            val tmp = java.io.File(dir, ".${file.name}.part")
            tmp.writeBytes(bytes)
            if (!tmp.renameTo(file)) {
                tmp.copyTo(file, overwrite = true)
                tmp.delete()
            }
            file
        }
    }

    private fun uri(context: android.content.Context, file: java.io.File): android.net.Uri =
        androidx.core.content.FileProvider.getUriForFile(context, "${context.packageName}.files", file)

    private fun mime(file: java.io.File): String =
        android.webkit.MimeTypeMap.getSingleton().getMimeTypeFromExtension(file.extension.lowercase()) ?: "application/octet-stream"

    /** The file on the clipboard, as iOS's Copy puts it on the pasteboard. */
    fun copy(context: android.content.Context, file: java.io.File) {
        val clip = android.content.ClipData.newUri(context.contentResolver, file.name, uri(context, file))
        (context.getSystemService(android.content.Context.CLIPBOARD_SERVICE) as android.content.ClipboardManager).setPrimaryClip(clip)
    }

    fun share(context: android.content.Context, file: java.io.File, type: String = mime(file)) {
        val u = uri(context, file)
        val send = android.content.Intent(android.content.Intent.ACTION_SEND).apply {
            this.type = type
            putExtra(android.content.Intent.EXTRA_STREAM, u)
            clipData = android.content.ClipData.newRawUri(file.name, u)
            addFlags(android.content.Intent.FLAG_GRANT_READ_URI_PERMISSION)
        }
        context.startActivity(android.content.Intent.createChooser(send, null).addFlags(android.content.Intent.FLAG_ACTIVITY_NEW_TASK))
    }
}
