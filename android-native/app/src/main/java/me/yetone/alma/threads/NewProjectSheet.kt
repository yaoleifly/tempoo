// New project from the phone: walk the computer's folders (GET
// /api/fs/browse, folders only) starting at its home folder, and make the
// one on screen a project (POST /api/workspaces). A folder that already is
// a project just opens it. Port of Threads/NewProjectSheet.swift (e5e1b359).
// The same folder walk picks a new agent workspace's folder
// (ComputerFolderSheet; Threads/ComputerFolderPage.swift on iOS).

package me.yetone.alma.threads

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import me.yetone.alma.app.AppModel
import me.yetone.alma.chat.Workspace
import me.yetone.alma.design.*
import me.yetone.alma.design.rememberSheetState
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.FolderListing
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.Haptics

private const val SHOW_HIDDEN_KEY = "newProject.showHidden"

@Composable
fun NewProjectSheet(app: AppModel, onDismiss: () -> Unit, onCreated: (Workspace) -> Unit) {
    val scope = rememberCoroutineScope()
    var creating by remember { mutableStateOf(false) }
    // `.interactiveDismissDisabled(creating)`.
    val sheet = rememberSheetState(mayClose = { !creating })
    fun dismiss(then: () -> Unit = {}) {
        scope.launch { sheet.hide() }.invokeOnCompletion { onDismiss(); then() }
    }

    // The folder the stack starts from: home at first (null), its parent
    // after "Enclosing Folder" (above the start there is no back button).
    // Headless screenshots may start elsewhere: ALMA_DEV_NEWPROJECT_PATH.
    var root by remember { mutableStateOf(DevFlags.env("ALMA_DEV_NEWPROJECT_PATH")?.takeIf { it.isNotEmpty() }) }
    val path = rememberNavPath()
    var showHidden by remember { mutableStateOf(Defaults.bool(SHOW_HIDDEN_KEY)) }
    var error by remember { mutableStateOf<String?>(null) }

    fun goUp(listing: FolderListing) {
        val parent = listing.parent ?: return
        Haptics.selection()
        if (path.isEmpty) root = parent else path.pop()
    }

    fun goHome() {
        Haptics.selection()
        path.set(emptyList())
        root = null
    }

    fun create(p: String) {
        if (creating) return
        creating = true
        scope.launch {
            try {
                val ws = app.createProject(p)
                Haptics.notify(Haptics.Notify.Success)
                creating = false
                dismiss { onCreated(ws) }
            } catch (e: Throwable) {
                creating = false
                error = me.yetone.alma.support.ErrorText.of(e, "Something went wrong.")
            }
        }
    }

    val options = FolderOptions(
        showHidden = showHidden,
        setShowHidden = { showHidden = it; Defaults.set(SHOW_HIDDEN_KEY, it) },
        creating = creating,
        onUp = ::goUp,
        onHome = ::goHome,
        onPick = ::create,
        onCancel = { if (!creating) dismiss() },
        // An existing project goes through the same call: the server hands it back.
        pickTitle = { p -> if (app.projectWorkspaces.any { it.path == p }) "Open Project" else "Use This Folder" },
        mark = { p -> if (app.projectWorkspaces.any { it.path == p }) "Project" else null },
    )

    IosSheet(onDismiss = { if (!creating) onDismiss() }, state = sheet, background = Theme.Surface.grouped, grabber = false) {
        Box(Modifier.fillMaxSize()) {
            NavStack(
                path,
                background = Theme.Surface.grouped,
                root = { key(root ?: "~") { FolderPage(app, root, isRoot = true, options) } },
                page = { p -> FolderPage(app, p, isRoot = false, options) },
            )
        }
    }

    error?.let { msg ->
        IosAlert(
            title = "Couldn't create the project",
            message = msg,
            buttons = listOf(AlertButton("OK", AlertButton.Role.Cancel)),
            onDismiss = { error = null },
        )
    }
}

private class FolderOptions(
    val showHidden: Boolean,
    val setShowHidden: (Boolean) -> Unit,
    val creating: Boolean,
    val onUp: (FolderListing) -> Unit,
    val onHome: () -> Unit,
    val onPick: (String) -> Unit,
    val onCancel: () -> Unit,
    /** The pick button's title for the folder on screen. */
    val pickTitle: (String) -> String = { "Use This Folder" },
    /** A folder set apart in the list, with its tag. */
    val mark: (String) -> String? = { null },
)

/** A folder on the computer, picked by walking its folders from [start]
 *  (null: home) — for a new agent workspace, instead of typing a path. */
@Composable
fun ComputerFolderSheet(
    app: AppModel,
    start: String?,
    onDismiss: () -> Unit,
    /** The computer walked: null for the one on screen. */
    api: AlmaApi? = null,
    onPick: (String) -> Unit,
) {
    val scope = rememberCoroutineScope()
    val sheet = rememberSheetState()
    fun dismiss(then: () -> Unit = {}) {
        scope.launch { sheet.hide() }.invokeOnCompletion { onDismiss(); then() }
    }
    var root by remember { mutableStateOf(start) }
    val path = rememberNavPath()
    var showHidden by remember { mutableStateOf(Defaults.bool(SHOW_HIDDEN_KEY)) }
    val options = FolderOptions(
        showHidden = showHidden,
        setShowHidden = { showHidden = it; Defaults.set(SHOW_HIDDEN_KEY, it) },
        creating = false,
        onUp = { l ->
            l.parent?.let { parent ->
                Haptics.selection()
                if (path.isEmpty) root = parent else path.pop()
            }
        },
        onHome = {
            Haptics.selection()
            path.set(emptyList())
            root = null
        },
        onPick = { p ->
            Haptics.selection()
            dismiss { onPick(p) }
        },
        onCancel = { dismiss() },
    )
    IosSheet(onDismiss = onDismiss, state = sheet, background = Theme.Surface.grouped, grabber = false) {
        Box(Modifier.fillMaxSize()) {
            NavStack(
                path,
                background = Theme.Surface.grouped,
                root = { key(root ?: "~") { FolderPage(app, root, isRoot = true, options, api) } },
                page = { p -> FolderPage(app, p, isRoot = false, options, api) },
            )
        }
    }
}

/** Shown as on the computer's own terminal: home as `~`. */
private fun display(p: String, home: String): String = when {
    p == home -> "~"
    p.startsWith("$home/") || p.startsWith("$home\\") -> "~" + p.removePrefix(home)
    else -> p
}

/** A path's last name; a Windows computer's paths use `\` (`D:\` is "D:"). */
private fun lastComponent(p: String): String = p.trimEnd('/', '\\').substringAfterLast('/').substringAfterLast('\\')

/** One folder: its subfolders to step into, and "Use This Folder". */
@Composable
private fun FolderPage(app: AppModel, path: String?, isRoot: Boolean, o: FolderOptions, computer: AlmaApi? = null) {
    val nav = LocalNav.current
    var listing by remember { mutableStateOf<FolderListing?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var reload by remember { mutableIntStateOf(0) }
    var menu by remember { mutableStateOf(false) }
    var naming by remember { mutableStateOf(false) }
    var newName by remember { mutableStateOf("") }
    var making by remember { mutableStateOf(false) }
    var makeError by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()

    // Makes the folder named in the alert here, then steps into it: a new
    // folder is made to be picked.
    fun makeFolder() {
        val name = newName.trim()
        val api = computer ?: app.api
        val here = listing?.path
        if (api == null || here == null || name.isEmpty() || making) return
        making = true
        scope.launch {
            try {
                val made = api.createFolder(here, name)
                Haptics.selection()
                reload++
                nav?.push(made)
            } catch (e: Throwable) {
                if (e is kotlinx.coroutines.CancellationException) throw e
                makeError = me.yetone.alma.support.ErrorText.of(e, "Something went wrong.")
            } finally {
                making = false
            }
        }
    }

    LaunchedEffect(o.showHidden, reload) {
        val api = computer ?: app.api
        if (api == null) {
            error = "Not connected to your computer."
            return@LaunchedEffect
        }
        error = null
        try {
            listing = api.browseFolders(listing?.path ?: path, o.showHidden)
        } catch (e: Throwable) {
            if (e is kotlinx.coroutines.CancellationException) throw e
            if (listing == null) error = me.yetone.alma.support.ErrorText.of(e, "Something went wrong.")
        }
    }

    val l = listing
    val title = when {
        l == null -> path?.let { lastComponent(it) } ?: "Home"
        l.path == l.home -> "Home"
        else -> lastComponent(l.path).ifEmpty { l.path }
    }

    Box(Modifier.fillMaxSize().background(Theme.Surface.grouped)) {
        Column(Modifier.fillMaxSize()) {
            LazyColumn(Modifier.weight(1f).fillMaxWidth().glassSource(), contentPadding = PaddingValues(top = 11.dp + 54.dp + 8.dp, bottom = 16.dp)) {
                when {
                    l != null -> folderItems(l, o.showHidden, o.mark) { nav?.push(it) }
                    error != null -> item {
                        ContentUnavailable(
                            "Can't open this folder", "exclamationmark.triangle", error,
                            Modifier.padding(top = 67.dp),
                        ) {
                            // A plain `Button` in the Form's row: label-coloured text.
                            T("Try Again", IosFont.body, Theme.Text.primary, Modifier.pressable { reload++ }.padding(horizontal = 12.dp, vertical = 6.dp))
                        }
                    }
                    else -> item { Box(Modifier.fillMaxWidth().padding(top = 24.dp), contentAlignment = Alignment.Center) { Spinner() } }
                }
            }
            // A Windows computer's drive list is a place to pass through, not a folder.
            if (l != null && !l.drives) {
                // `.safeAreaInset(edge: .bottom)`: the prominent button on the page's own colour.
                Box(
                    Modifier.fillMaxWidth().background(Theme.Surface.grouped).navigationBarsPadding()
                        .padding(horizontal = Theme.Spacing.gutter).padding(top = 8.dp, bottom = 8.dp),
                ) {
                    ProminentButton(Modifier.fillMaxWidth(), radius = 25.dp, height = 50.dp, enabled = !o.creating, onClick = { o.onPick(l.path) }) {
                        if (o.creating) Spinner(SpinnerSize.small, androidx.compose.ui.graphics.Color.White)
                        else T(o.pickTitle(l.path), IosFont.body.semibold)
                    }
                }
            }
        }
        NavBar(
            title = { NavTitle(title) },
            modifier = Modifier.consumeWindowInsets(WindowInsets.statusBars),
            scrollEdge = Theme.Surface.grouped,
            inSheet = true,
            leading = {
                if (isRoot) NavTextButton("Cancel") { o.onCancel() }
                else NavCircleButton("chevron.left", "Back") { nav?.pop() }
            },
            trailing = {
                Box {
                    NavButtonGroup {
                        NavGroupIcon("folder.badge.plus", enabled = l != null && !l.drives && !making, contentDescription = "New Folder") {
                            newName = ""
                            naming = true
                        }
                        NavGroupIcon("ellipsis", contentDescription = "Options") { menu = true }
                    }
                    IosMenu(menu, { menu = false }, buildList {
                        if (isRoot && l?.parent != null) add(MenuItem("Enclosing Folder", "arrow.up") { o.onUp(l) })
                        add(MenuItem("Home", icon = threadMenuIcon("house")) { o.onHome() })
                        add(MenuItem("Show Hidden Folders", icon = threadMenuIcon("eye"), checked = o.showHidden) { o.setShowHidden(!o.showHidden) })
                    }, alignment = Alignment.TopEnd) // over the button, as iOS 26 opens it
                }
            },
        )
    }
    if (naming) {
        IosAlert(
            title = "New Folder",
            buttons = listOf(
                AlertButton("Cancel", AlertButton.Role.Cancel),
                AlertButton("Create") { makeFolder() },
            ),
            onDismiss = { naming = false },
            field = AlertField("Name", newName, { newName = it }, autocap = false),
        )
    }
    makeError?.let { msg ->
        IosAlert(
            title = "Couldn't create the folder",
            message = msg,
            buttons = listOf(AlertButton("OK", AlertButton.Role.Cancel)),
            onDismiss = { makeError = null },
        )
    }
}

/** A folder's path and its subfolders. A computer sends up to 2,000 of them; those near the screen are made. */
internal fun LazyListScope.folderItems(l: FolderListing, showHidden: Boolean, mark: (String) -> String?, onOpen: (String) -> Unit) {
    item(key = "path") {
        // `.font(.footnote.monospaced())`, truncating at the head. iOS allows
        // two lines; Compose only head-truncates a single line.
        T(
            // A section header's colour (measured (219,222,227) dark), its
            // glyphs 18.6pt above the card.
            display(l.path, l.home), IosFont.footnote.copy(fontFamily = FontFamily.Monospace), Theme.Text.primary,
            Modifier.padding(start = 32.dp, end = 32.dp, top = 6.5.dp, bottom = 10.dp), maxLines = 1, overflow = TextOverflow.StartEllipsis,
        )
    }
    if (l.entries.isEmpty()) item(key = "none") {
        IosSection {
            IosRow(separator = false) {
                T(if (showHidden) "No folders inside." else "No folders inside. Hidden folders aren't shown.",
                    IosFont.subheadline, Theme.Text.secondary)
            }
        }
    } else iosSection(l.entries, { "/" + it.path }, if (l.truncated) "Only the first ${l.entries.size} folders are shown." else null) { i, e ->
        IosRow(
            onClick = { onOpen(e.path) },
            separator = i < l.entries.lastIndex,
            separatorInset = 16.dp + 22.dp + 12.dp,
            contentPadding = PaddingValues(horizontal = 16.dp, vertical = 11.dp),
        ) {
            FolderRow(e.name, mark(e.path))
            Spacer(Modifier.width(12.dp))
            DisclosureChevron()
        }
    }
}

@Composable
private fun RowScope.FolderRow(name: String, tag: String?) {
    Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        Box(Modifier.width(22.dp), contentAlignment = Alignment.Center) {
            Sym(if (tag != null) "folder.fill" else "folder", 15.dp, if (tag != null) Theme.accent else Theme.Text.secondary)
        }
        T(name, IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
        if (tag != null) T(tag, IosFont.caption, Theme.Text.secondary)
    }
}
