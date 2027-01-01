// The phone's answer to the desktop artifact sidebar: a sheet over the
// chat with the project's files, the changes this thread made, and the
// Mac's browser and terminals live. Files drill down folder by folder like
// the Files app; Changes lists every path the agent touched and opens to a
// line diff; Browser streams the sidebar browser and takes taps back;
// Terminal mirrors the Mac's PTYs and takes keystrokes back; Screen shows
// the whole Mac desktop live and drives it.

package me.yetone.alma.artifacts

import me.yetone.alma.design.iosBottomSafeArea
import me.yetone.alma.design.iosBottomInset
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.material3.pulltorefresh.rememberPullToRefreshState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import me.yetone.alma.app.LocalApp
import me.yetone.alma.chat.ImageAnnotation
import me.yetone.alma.chat.ImageLightboxView
import me.yetone.alma.chat.Lightbox
import me.yetone.alma.chat.LocalLightbox
import me.yetone.alma.design.BorderedButton
import me.yetone.alma.design.ContentUnavailable
import me.yetone.alma.design.Disclosure
import me.yetone.alma.design.FullScreenCover
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosMenu
import me.yetone.alma.design.ListSeparator
import me.yetone.alma.design.LocalNav
import me.yetone.alma.design.LocalSheetGlass
import me.yetone.alma.design.MenuItem
import me.yetone.alma.design.NavBar
import me.yetone.alma.design.NavCircleButton
import me.yetone.alma.design.NavPath
import me.yetone.alma.design.NavStack
import me.yetone.alma.design.NavTitle
import me.yetone.alma.design.SectionNavBar
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.dyn
import me.yetone.alma.design.medium
import me.yetone.alma.design.pressableRow
import me.yetone.alma.design.semibold
import me.yetone.alma.settings.Feature
import me.yetone.alma.settings.shows
import me.yetone.alma.support.Haptics
import me.yetone.alma.threads.relative

object WorkspaceSheet {
    enum class Tab(val rawValue: String) {
        Files("files"), Changes("changes"), Browser("browser"), Terminal("terminal"), Screen("screen");

        val label: String
            get() = when (this) {
                Files -> "Files"
                Changes -> "Changes"
                Browser -> "Browser"
                Terminal -> "Terminal"
                Screen -> "Screen"
            }
        val title: String get() = label

        /** Its check in Settings → Features to Show; null: always there. */
        val feature: Feature?
            get() = when (this) {
                Files, Screen -> null
                Changes -> Feature.Git
                Browser -> Feature.Browser
                Terminal -> Feature.Terminal
            }
    }
}

/**
 * The sheet's content (the caller presents it in an `IosSheet`).
 * [tab] is owned by the chat so a tap on the screen thumbnail lands on
 * Screen. [onImageEdit] is Annotate & Edit for an image opened from Files:
 * the chat uploads the marked-up copy and sends the edit as a message (or
 * no pencil shows).
 */
@Composable
fun WorkspaceSheet(
    ws: WorkspaceModel,
    tab: WorkspaceSheet.Tab,
    onTab: (WorkspaceSheet.Tab) -> Unit,
    onImageEdit: (suspend (ImageAnnotation.Result) -> Unit)? = null,
    onDismiss: () -> Unit,
) {
    val path = remember { NavPath() }
    val lightbox = remember { Lightbox() }

    var seenTab by remember { mutableStateOf(tab) }
    LaunchedEffect(tab) {
        if (tab != seenTab) {
            Haptics.selection()
            seenTab = tab
        }
    }

    // A tool row asked for a specific file: land on it directly.
    LaunchedEffect(ws.openRequest) {
        val route = ws.openRequest ?: return@LaunchedEffect
        ws.openRequest = null
        onTab(if (route is WorkspaceRoute.Changes) WorkspaceSheet.Tab.Changes else WorkspaceSheet.Tab.Files)
        path.set(listOf(route.navId))
    }
    LaunchedEffect(ws.workspaceId) {
        // Re-runs if the thread's workspace arrives after the sheet opened.
        ws.connect()
        ws.loadAll()
    }
    DisposableEffect(Unit) { onDispose { ws.disconnect() } }

    CompositionLocalProvider(LocalLightbox provides lightbox) {
        NavStack(
            path,
            root = { WorkspaceRoot(ws, tab, onTab, onDismiss) },
            page = { id ->
                when (val route = workspaceRoute(id)) {
                    is WorkspaceRoute.Folder -> FolderView(ws, route.path)
                    is WorkspaceRoute.File -> FilePreviewView(ws, route.path, onOpenInBrowser = { p ->
                        // The desktop's "Open in built-in browser": the computer's
                        // Alma browser loads the page, and the sheet shows it on Browser.
                        ws.openPageInBrowser(p)
                        path.set(emptyList())
                        onTab(WorkspaceSheet.Tab.Browser)
                    })
                    is WorkspaceRoute.Changes -> FileChangesView(ws, route.path)
                    null -> {}
                }
            },
        )
    }

    val item = lightbox.item
    FullScreenCover(item != null, onDismiss = { lightbox.item = null }, darkTop = true, inPage = true) {
        if (item != null) ImageLightboxView(item, dismiss = { lightbox.item = null }, onEdit = onImageEdit)
    }
}

/** Routes as NavStack ids. */
internal val WorkspaceRoute.navId: String
    get() = when (this) {
        is WorkspaceRoute.Folder -> "folder:$path"
        is WorkspaceRoute.File -> "file:$path"
        is WorkspaceRoute.Changes -> "changes:$path"
    }

internal fun workspaceRoute(id: String): WorkspaceRoute? = when {
    id.startsWith("folder:") -> WorkspaceRoute.Folder(id.removePrefix("folder:"))
    id.startsWith("file:") -> WorkspaceRoute.File(id.removePrefix("file:"))
    id.startsWith("changes:") -> WorkspaceRoute.Changes(id.removePrefix("changes:"))
    else -> null
}

internal fun NavPath.push(route: WorkspaceRoute) {
    val id = route.navId
    if (ids.lastOrNull() != id) push(id)
}

@Composable
private fun WorkspaceRoot(
    ws: WorkspaceModel,
    tab: WorkspaceSheet.Tab,
    onTab: (WorkspaceSheet.Tab) -> Unit,
    onDismiss: () -> Unit,
) {
    val scope = rememberCoroutineScope()
    var menu by remember { mutableStateOf(false) }
    Column(Modifier.fillMaxSize().background(Theme.Surface.background)) {
        // Without the hidden ones, the one open kept.
        val settings = LocalApp.current?.settings
        SectionNavBar(
            ws.workspace?.displayName ?: "Workspace",
            WorkspaceSheet.Tab.entries.filter { t -> t == tab || settings == null || t.feature?.let(settings::shows) != false },
            tab, { it.label }, onTab,
            onDone = onDismiss,
            detail = { t -> if (t == WorkspaceSheet.Tab.Changes && ws.hasChanges) "${t.label} · ${ws.groups.size}" else t.label },
            leading = {
                Box {
                    NavCircleButton("ellipsis.circle", "More") { menu = true }
                    IosMenu(
                        menu, { menu = false },
                        listOf(
                            MenuItem("Show Hidden Files", checked = ws.showHidden) { ws.showHidden = !ws.showHidden },
                            MenuItem("Refresh", "arrow.clockwise") { scope.launch { ws.loadAll() } },
                        ),
                        // iOS 26 grows a bar button's menu over the button.
                    )
                }
            },
        )
        // The screen is only ever full screen: its tab is the page under the
        // cover, and closing the cover goes back to the tab before it.
        var beforeScreen by remember { mutableStateOf(WorkspaceSheet.Tab.Files) }
        LaunchedEffect(tab) { if (tab != WorkspaceSheet.Tab.Screen) beforeScreen = tab }
        Box(Modifier.weight(1f).fillMaxWidth()) {
            when (tab) {
                WorkspaceSheet.Tab.Files -> FolderView(ws, null)
                WorkspaceSheet.Tab.Changes -> ChangesListView(ws)
                WorkspaceSheet.Tab.Browser -> BrowserLiveView(ws)
                WorkspaceSheet.Tab.Terminal -> TerminalTabView(ws)
                WorkspaceSheet.Tab.Screen -> {
                    Box(Modifier.fillMaxSize().background(me.yetone.alma.design.Theme.Surface.grouped))
                    me.yetone.alma.design.FullScreenCover(visible = true, onDismiss = { onTab(beforeScreen) }, darkTop = true, darkBottom = false) {
                        ScreenLiveView(ws.screen) { onTab(beforeScreen) }
                    }
                }
            }
        }
    }
}

/** A pushed page: the inline bar with a back button, its title and its own
 *  toolbar items, over the page's content. */
@Composable
internal fun WorkspacePage(
    title: String,
    trailing: @Composable RowScope.() -> Unit = {},
    /** Nothing scrolls under the bar (an error or empty state). */
    still: Boolean = false,
    content: @Composable ColumnScope.() -> Unit,
) {
    val nav = LocalNav.current
    Column(Modifier.fillMaxSize().background(Theme.Surface.background)) {
        val glass = LocalSheetGlass.current
        androidx.compose.runtime.CompositionLocalProvider(LocalSheetGlass provides if (still) glass?.copy(still = true) else glass) {
            NavBar(
                title = { NavTitle(title) },
                leading = { if (nav != null) NavCircleButton("chevron.left", "Back") { nav.pop() } },
                trailing = trailing,
            )
        }
        content()
    }
}

/** `.refreshable` over a plain List. */
@Composable
private fun RefreshableList(onRefresh: suspend () -> Unit, content: androidx.compose.foundation.lazy.LazyListScope.() -> Unit) {
    val scope = rememberCoroutineScope()
    var refreshing by remember { mutableStateOf(false) }
    PullToRefreshBox(
        isRefreshing = refreshing,
        onRefresh = {
            refreshing = true
            scope.launch {
                try { onRefresh() } finally { refreshing = false }
            }
        },
        state = rememberPullToRefreshState(),
        modifier = Modifier.fillMaxSize(),
    ) {
        LazyColumn(
            Modifier.fillMaxSize(),
            contentPadding = PaddingValues(bottom = iosBottomInset),
            content = content,
        )
    }
}

/**
 * A plain-list row separator, inset to the text after the 28pt glyph and
 * 16pt short of the trailing edge. iOS 26 plain Lists also draw one above
 * the first row and below the last (measured).
 */
@Composable
private fun RowSeparator() {
    ListSeparator(Modifier.padding(start = Theme.Spacing.gutter + 40.dp, end = Theme.Spacing.gutter))
}

// MARK: - Files

/** A folder of the workspace; null = the root (which keeps the sheet's own
 *  title, the workspace name; subfolders take theirs). */
@Composable
fun FolderView(ws: WorkspaceModel, folder: String?) {
    if (folder != null) {
        WorkspacePage(folder.substringAfterLast('/')) { FolderBody(ws, folder) }
    } else {
        Column(Modifier.fillMaxSize().background(Theme.Surface.background)) { FolderBody(ws, null) }
    }
}

@Composable
private fun FolderBody(ws: WorkspaceModel, folder: String?) {
    val nav = LocalNav.current
    val scope = rememberCoroutineScope()
    val nodes = ws.children(folder)
    Box(Modifier.fillMaxSize().background(Theme.Surface.background)) {
        when {
            ws.workspaceMissing || ws.workspaceId == null -> Centered {
                ContentUnavailable(
                    "No project", "folder.badge.questionmark",
                    "This chat isn't in a project, so there are no files to browse.",
                )
            }
            !ws.filesLoaded -> Column(Modifier.fillMaxSize()) {
                repeat(8) { FileRowSkeleton() }
            }
            ws.filesError != null -> Centered {
                ContentUnavailable("Couldn't load files", "exclamationmark.triangle", ws.filesError) {
                    BorderedButton("Try Again") { scope.launch { ws.loadFiles() } }
                }
            }
            nodes.isEmpty() -> Centered {
                ContentUnavailable("Empty folder", "folder", "Nothing here yet.")
            }
            else -> RefreshableList({ ws.loadFiles() }) {
                // The summary row's separator is hidden on iOS, and with it the
                // line over the first file.
                itemsIndexed(nodes, key = { _, n -> n.id }) { i, n ->
                    Row(
                        Modifier.fillMaxWidth()
                            .pressableRow {
                                nav?.push(if (n.isDirectory) WorkspaceRoute.Folder(n.path) else WorkspaceRoute.File(n.path))
                            }
                            .padding(horizontal = Theme.Spacing.gutter),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Box(Modifier.weight(1f)) { FileRow(n) }
                        Disclosure()
                    }
                    RowSeparator()
                }
            }
        }
    }
}

@Composable
private fun Centered(content: @Composable () -> Unit) {
    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { content() }
}

// `.padding(.vertical, 6)`; SwiftUI rows come out 52pt (measured), one
// more than Inter's two lines plus that padding make here.
@Composable
fun FileRow(node: FileNode) {
    val kind = FileKind.of(node.name, node.isDirectory)
    val context = LocalContext.current
    Row(
        // iOS pitches these rows 52.0pt (156px at 3x); with Inter on SF's
        // metrics (Type.kt) 6.5 a side lands on it.
        Modifier.fillMaxWidth().padding(vertical = 6.5.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        FileGlyph(kind)
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            T(node.name, IosFont.body, Sys.label, maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
            if (node.isDirectory) {
                val n = node.children.size
                T(if (n == 0) "Empty" else "$n item${if (n == 1) "" else "s"}", IosFont.footnote, Sys.secondaryLabel)
            } else {
                val parts = buildList {
                    node.size?.let { add(me.yetone.alma.support.ByteCount.file(it.toLong())) }
                    node.modifiedAt?.let { add(relative(it.toEpochMilli())) }
                }
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    parts.forEachIndexed { i, s ->
                        if (i > 0) T("·", IosFont.footnote, Sys.secondaryLabel, maxLines = 1)
                        T(s, IosFont.footnote, Sys.secondaryLabel, maxLines = 1)
                    }
                }
            }
        }
    }
}

/** A 28pt tile with the file's symbol; folders read in the accent, files stay quiet. */
@Composable
fun FileGlyph(kind: FileKind) {
    val folder = kind == FileKind.Folder
    Box(
        Modifier.size(28.dp).clip(RoundedCornerShape(7.dp))
            .background(if (folder) Theme.accent.copy(alpha = 0.14f) else Theme.Surface.code),
        contentAlignment = Alignment.Center,
    ) {
        // SF's 12pt semibold folder inks 13pt wide; Sym at 12 drew 14.
        Sym(kind.symbol, 11.1.dp, if (folder) Theme.accent else Sys.secondaryLabel)
    }
}

@Composable
fun FileRowSkeleton() {
    Row(
        Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter).padding(vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Box(Modifier.size(28.dp).clip(RoundedCornerShape(7.dp)).background(Theme.Surface.code))
        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Box(Modifier.size(160.dp, 13.dp).clip(RoundedCornerShape(4.dp)).background(Theme.Surface.code))
            Box(Modifier.size(70.dp, 10.dp).clip(RoundedCornerShape(4.dp)).background(Theme.Surface.code))
        }
    }
}

// MARK: - Changes

@Composable
fun ChangesListView(ws: WorkspaceModel) {
    val nav = LocalNav.current
    Box(Modifier.fillMaxSize().background(Theme.Surface.background)) {
        val groups = ws.groups
        when {
            !ws.changesLoaded -> Centered { Spinner() }
            groups.isEmpty() -> Centered {
                ContentUnavailable(
                    "No changes yet", "pencil.line",
                    "Files the agent writes or edits in this chat will show up here.",
                )
            }
            else -> RefreshableList({ ws.loadChanges() }) {
                item(key = "summary") {
                    Row(
                        // A plain List row on iOS 26 is never shorter than ~52pt, so the
                        // footnote sits centred in that, not in its insets.
                        Modifier.fillMaxWidth().heightIn(min = 52.dp).padding(horizontal = Theme.Spacing.gutter).padding(top = 4.dp, bottom = 6.dp),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        DiffCount(groups.sumOf { it.added }, groups.sumOf { it.removed }, IosFont.footnote)
                        T("in ${groups.size} file${if (groups.size == 1) "" else "s"}", IosFont.footnote, Sys.secondaryLabel)
                    }
                }
                // The summary row's separator is hidden on iOS, and with it the
                // line over the first file.
                itemsIndexed(groups, key = { _, g -> g.id }) { i, g ->
                    Row(
                        Modifier.fillMaxWidth()
                            .pressableRow { nav?.push(WorkspaceRoute.Changes(g.filePath)) }
                            .padding(horizontal = Theme.Spacing.gutter),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Box(Modifier.weight(1f)) { ChangeRow(g) }
                        Spacer(Modifier.width(8.dp))
                        Disclosure()
                    }
                    RowSeparator()
                }
            }
        }
    }
}

@Composable
fun ChangeRow(group: FileChangeGroup) {
    Row(
        // iOS pitches these rows 52.0pt (156px at 3x); with Inter on SF's
        // metrics (Type.kt) 6.5 a side lands on it.
        Modifier.fillMaxWidth().padding(vertical = 6.5.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        FileGlyph(FileKind.of(group.name, false))
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            T(group.name, IosFont.body, Sys.label, maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                if (group.folder.isNotEmpty()) {
                    me.yetone.alma.design.PathLine(group.folder, IosFont.footnote, Sys.secondaryLabel, Modifier.weight(1f, fill = false))
                }
                if (group.writes.size > 1) {
                    if (group.folder.isNotEmpty()) T("·", IosFont.footnote, Sys.secondaryLabel)
                    T("${group.writes.size} changes", IosFont.footnote, Sys.secondaryLabel, maxLines = 1)
                }
            }
        }
        DiffCount(group.added, group.removed, IosFont.footnote)
    }
}

/** "+12 −3" in the conventional colours, digits monospaced so columns line up. */
@Composable
fun DiffCount(added: Int, removed: Int, style: TextStyle = IosFont.body) {
    val s = style.medium.copy(fontFeatureSettings = "tnum")
    Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        T("+$added", s, Diff.addedText.value, maxLines = 1)
        T("−$removed", s, Diff.removedText.value, maxLines = 1)
    }
}

internal object Diff {
    val addedText = dyn(0xff1f7a3e, 0xff98c379)
    val removedText = dyn(0xffb4373b, 0xffe06c75)
    val addedFill = dyn(0xff2ea043, 0xff98c379)
    val removedFill = dyn(0xffd73a49, 0xffe06c75)
    const val fillAlpha = 0.14f
}
