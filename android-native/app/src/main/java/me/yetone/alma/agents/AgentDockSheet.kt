// The herdr chat's dock (AgentDockModel) as a sheet, laid out as a thread's
// WorkspaceSheet: a segmented picker over Files · Changes · Git · Terminal
// · Outputs. Port of Agents/AgentDockSheet.swift.

package me.yetone.alma.agents

import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.material3.pulltorefresh.rememberPullToRefreshState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.withContext
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import me.yetone.alma.app.LocalApp
import me.yetone.alma.artifacts.DiffCount
import me.yetone.alma.artifacts.DiffBlocks
import me.yetone.alma.artifacts.DiffSides
import me.yetone.alma.artifacts.diffBlocks
import me.yetone.alma.artifacts.diffItems
import me.yetone.alma.artifacts.rememberDiffLook
import me.yetone.alma.artifacts.rememberDiffs
import me.yetone.alma.artifacts.FileGlyph
import me.yetone.alma.artifacts.FileKind
import me.yetone.alma.artifacts.GitFile
import me.yetone.alma.artifacts.GitStatus
import me.yetone.alma.artifacts.TerminalTabView
import me.yetone.alma.artifacts.UnifiedDiff
import me.yetone.alma.chat.ImageLightboxView
import me.yetone.alma.chat.Lightbox
import me.yetone.alma.chat.LocalLightbox
import me.yetone.alma.design.AlertButton
import me.yetone.alma.design.ContentUnavailable
import me.yetone.alma.design.Disclosure
import me.yetone.alma.design.FullScreenCover
import me.yetone.alma.design.IosAlert
import me.yetone.alma.design.IosConfirmationDialog
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosMenu
import me.yetone.alma.design.ListSeparator
import me.yetone.alma.design.LocalNav
import me.yetone.alma.design.MenuItem
import me.yetone.alma.design.Mono
import me.yetone.alma.design.NavBar
import me.yetone.alma.design.NavCircleButton
import me.yetone.alma.design.NavPath
import me.yetone.alma.design.NavStack
import me.yetone.alma.design.NavTextButton
import me.yetone.alma.design.NavTitle
import me.yetone.alma.design.PathLine
import me.yetone.alma.design.ProminentButton
import me.yetone.alma.design.SegmentedPicker
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.SwipeAction
import me.yetone.alma.design.SwipeRow
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.settings.Feature
import me.yetone.alma.settings.shows
import me.yetone.alma.design.iosBottomInset
import me.yetone.alma.design.bold
import me.yetone.alma.design.medium
import me.yetone.alma.design.pressable
import me.yetone.alma.design.pressableRow
import me.yetone.alma.design.semibold
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.L10n
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale

enum class AgentDockTab(val raw: String, val label: String) {
    Files("files", "Files"),
    Changes("changes", "Changes"),
    Git("git", "Git"),
    Terminal("terminal", "Terminal"),
    Outputs("outputs", "Outputs");

    /** Its check in Settings → Features to Show; null: always there. */
    val feature: Feature?
        get() = when (this) {
            Files -> null
            Changes, Git -> Feature.Git
            Terminal -> Feature.Terminal
            Outputs -> Feature.Outputs
        }

    companion object {
        fun of(raw: String?): AgentDockTab? = entries.firstOrNull { it.raw == raw }
    }
}

/** Routes pushed over the dock's root, as NavStack ids. */
internal object AgentDockRoutes {
    /** A file's diff in git; the file itself is kept by id while shown. */
    fun git(f: GitFile) = "git:" + f.id

    /** The edits the chat (or a subagent, by its call's id) made to a file,
     *  by its path on the computer. */
    fun changes(path: String, subagent: String?) = "changes:" + (subagent ?: "") + "|" + path

    /** (path, subagent) of a `changes:` id. */
    fun parseChanges(id: String): Pair<String, String?> {
        val rest = id.removePrefix("changes:")
        val sub = rest.substringBefore('|')
        return rest.substringAfter('|') to sub.ifEmpty { null }
    }
}

/** The sheet's content (the caller presents it in an `IosSheet`). [title]
 *  is the folder's name. */
@Composable
fun AgentDockSheet(model: AgentDockModel, title: String, initial: AgentDockTab = AgentDockTab.Files, onDismiss: () -> Unit) {
    val path = remember { NavPath() }
    val lightbox = remember { Lightbox() }
    var tab by remember { mutableStateOf(initial) }
    /** A file's text, for the page that picks a passage of it to quote. */
    val quoting = remember { mutableStateMapOf<String, String>() }
    /** The git files whose diff pages are open, by id. */
    val gitFiles = remember { mutableStateMapOf<String, GitFile>() }
    val fileQuote = LocalHerdrFileQuote.current

    LaunchedEffect(model) {
        launch { model.resolve() }
        launch { model.loadHistory() }
        launch { model.files.loadFiles() }
    }

    CompositionLocalProvider(LocalLightbox provides lightbox, LocalDockGitFiles provides gitFiles) {
        NavStack(
            path,
            root = {
                AgentDockRoot(model, title, tab, { t ->
                    if (t != tab) {
                        Haptics.selection()
                        tab = t
                        path.set(emptyList())
                    }
                }, onDismiss)
            },
            page = { id ->
                when {
                    id.startsWith("folder:") -> {
                        val p = id.removePrefix("folder:")
                        AgentFilesPage(p.substringAfterLast('/')) { AgentFolderBody(model.files, p) }
                    }
                    id.startsWith("file:") -> AgentFilePreview(model.files, id.removePrefix("file:")) { p, text ->
                        quoting[p] = text
                        path.push("quote:$p")
                    }
                    id.startsWith("quote:") -> {
                        val p = id.removePrefix("quote:")
                        val text = quoting[p]
                        if (text != null && fileQuote != null) AgentFileQuotePage(p, text, fileQuote)
                    }
                    id.startsWith("git:") -> gitFiles[id.removePrefix("git:")]?.let { DockGitDiff(model, it) }
                    id.startsWith("changes:") -> {
                        val (p, sub) = AgentDockRoutes.parseChanges(id)
                        DockFileChanges(model, p, sub)
                    }
                }
            },
        )
    }

    model.failure?.let { message ->
        IosAlert(
            "Couldn't do that", message,
            listOf(AlertButton("OK", AlertButton.Role.Cancel)),
            onDismiss = { model.failure = null },
        )
    }
    val item = lightbox.item
    FullScreenCover(item != null, onDismiss = { lightbox.item = null }, darkTop = true, inPage = true) {
        if (item != null) ImageLightboxView(item, dismiss = { lightbox.item = null })
    }
}

private val LocalDockGitFiles = androidx.compose.runtime.staticCompositionLocalOf<MutableMap<String, GitFile>> { mutableMapOf() }

@Composable
private fun AgentDockRoot(
    model: AgentDockModel,
    title: String,
    tab: AgentDockTab,
    onTab: (AgentDockTab) -> Unit,
    onDismiss: () -> Unit,
) {
    val scope = rememberCoroutineScope()
    var menu by remember { mutableStateOf(false) }
    Column(Modifier.fillMaxSize().background(Theme.Surface.background)) {
        NavBar(
            title = { NavTitle(title) },
            leading = {
                Box {
                    NavCircleButton("ellipsis.circle", "More") { menu = true }
                    IosMenu(
                        menu, { menu = false },
                        buildList {
                            if (tab == AgentDockTab.Files) {
                                add(MenuItem("Show Hidden Files", checked = model.files.showHidden) {
                                    scope.launch { model.files.setShowHidden(!model.files.showHidden) }
                                })
                            }
                            add(MenuItem("Refresh", "arrow.clockwise") { scope.launch { refresh(model, tab) } })
                        },
                    )
                }
            },
            trailing = { NavTextButton("Done", weight = FontWeight.SemiBold) { onDismiss() } },
        )
        Box(
            Modifier.fillMaxWidth().background(Theme.Surface.background)
                .padding(horizontal = Theme.Spacing.gutter).padding(top = 11.5.dp, bottom = 8.dp),
        ) {
            // Without the hidden ones, the one open kept.
            val settings = LocalApp.current?.settings
            SegmentedPicker(AgentDockTab.entries.filter { t -> t == tab || settings == null || t.feature?.let(settings::shows) != false }, tab, { it.label }, onTab)
        }
        Box(Modifier.weight(1f).fillMaxWidth()) {
            when (tab) {
                AgentDockTab.Files -> AgentFolderBody(model.files, null)
                AgentDockTab.Changes -> DockChanges(model)
                AgentDockTab.Git -> DockGit(model)
                AgentDockTab.Terminal ->
                    if (model.resolved) TerminalTabView(model)
                    else Box(Modifier.fillMaxSize().background(Theme.Surface.background), contentAlignment = Alignment.Center) { Spinner() }
                AgentDockTab.Outputs -> DockOutputs(model)
            }
        }
    }
}

private suspend fun refresh(model: AgentDockModel, tab: AgentDockTab) {
    when (tab) {
        AgentDockTab.Files -> model.files.loadFiles()
        AgentDockTab.Changes, AgentDockTab.Outputs -> model.loadHistory()
        AgentDockTab.Git -> {
            model.resolve()
            model.refreshGit()
        }
        AgentDockTab.Terminal -> {
            model.resolve()
            model.loadTerminals()
        }
    }
}

// MARK: - Shared rows

/** `.refreshable` over a plain List. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun DockList(onRefresh: suspend () -> Unit, content: LazyListScope.() -> Unit) {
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
        modifier = Modifier.fillMaxSize().background(Theme.Surface.background),
    ) {
        LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = iosBottomInset + 12.dp), content = content)
    }
}

@Composable
private fun RowSeparator() {
    ListSeparator(Modifier.padding(start = Theme.Spacing.gutter + 40.dp, end = Theme.Spacing.gutter))
}

@Composable
private fun Centered(content: @Composable () -> Unit) {
    Box(Modifier.fillMaxSize().background(Theme.Surface.background), contentAlignment = Alignment.Center) { content() }
}

/** A file's row: its glyph, name and folder, with [trailing] at the end and
 *  a chevron when it opens something. */
@Composable
private fun DockFileRow(
    name: String,
    folder: String,
    detail: String? = null,
    onLongClick: (() -> Unit)? = null,
    onClick: (() -> Unit)? = null,
    trailing: @Composable () -> Unit = {},
) {
    Row(
        Modifier.fillMaxWidth()
            .then(if (onClick != null || onLongClick != null) Modifier.pressableRow(onLongClick = onLongClick) { onClick?.invoke() } else Modifier)
            .background(Theme.Surface.background)
            .padding(horizontal = Theme.Spacing.gutter).padding(vertical = 6.5.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        FileGlyph(FileKind.of(name, false))
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            T(name, IosFont.body, Sys.label, maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
            if (folder.isNotEmpty() || detail != null) {
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                    if (folder.isNotEmpty()) PathLine(folder, IosFont.footnote, Sys.secondaryLabel, Modifier.weight(1f, fill = false))
                    if (detail != null) {
                        if (folder.isNotEmpty()) T("·", IosFont.footnote, Sys.secondaryLabel, maxLines = 1)
                        T(detail, IosFont.footnote, Sys.secondaryLabel, maxLines = 1)
                    }
                }
            }
        }
        trailing()
        if (onClick != null) Disclosure()
    }
}

/** A pushed page's bar: back, a title with its line counts under it, and [trailing]. */
@Composable
private fun DockPageBar(title: String, added: Int?, removed: Int?, trailing: @Composable androidx.compose.foundation.layout.RowScope.() -> Unit = {}) {
    val nav = LocalNav.current
    NavBar(
        title = {
            Column(horizontalAlignment = Alignment.CenterHorizontally) {
                NavTitle(title)
                if (added != null && removed != null) DiffCount(added, removed, IosFont.caption)
            }
        },
        leading = { if (nav != null) NavCircleButton("chevron.left", "Back") { nav.pop() } },
        trailing = trailing,
        principal = true,
    )
}

// MARK: - Changes

/** Every edit the chat made, by file, in the order made (PM-209: an op
 *  log, never one write per path). */
@Composable
private fun DockChanges(model: AgentDockModel) {
    val nav = LocalNav.current
    val changes = model.changes(model.items)
    when {
        changes.isEmpty && !model.historyLoaded -> Centered { Spinner() }
        changes.isEmpty -> Centered {
            ContentUnavailable("No changes yet", "pencil.line", "Files the agent writes or edits in this chat will show up here.")
        }
        else -> DockList({ model.loadHistory() }) {
            val files = changes.files
            item("summary") {
                Row(
                    Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter).padding(top = 4.dp, bottom = 6.dp),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    DiffCount(changes.added, changes.removed, IosFont.footnote)
                    T("in ${files.size} file${if (files.size == 1) "" else "s"}", IosFont.footnote, Sys.secondaryLabel, maxLines = 1)
                }
            }
            // Newest first, as the desktop lists them.
            items(files.reversed(), key = { it.path }) { file ->
                val resolved = AgentDockPaths.resolve(file.path, model.cwd)
                DockFileRow(
                    file.name,
                    AgentDockPaths.relative(AgentDockPaths.resolve(file.folder, model.cwd), model.cwd),
                    detail = if (file.changes.size > 1) "${file.changes.size} changes" else null,
                    onClick = { nav?.push(AgentDockRoutes.changes(resolved, null)) },
                ) { DiffCount(file.added, file.removed, IosFont.footnote) }
                RowSeparator()
            }
        }
    }
}

/** One file's edits, each as its own diff, oldest first. */
@Composable
private fun DockFileChanges(model: AgentDockModel, path: String, subagent: String?) {
    val nav = LocalNav.current
    val items = if (subagent == null) model.items else (model.subagent?.items ?: emptyList())
    val changes = if (subagent == null) model.changes(items) else remember(items) { AgentTurnChanges(items.mapNotNull { it.tool }) }
    val file = changes.files.firstOrNull { AgentDockPaths.resolve(it.path, model.cwd) == path }
    val sides = remember(file) { file?.changes.orEmpty().map { DiffSides(it.old, it.new) } }
    Column(Modifier.fillMaxSize().background(Theme.Surface.background)) {
        DockPageBar(HerdrSent.name(path), file?.added, file?.removed) {
            if (AgentDockPaths.isInside(path, model.cwd)) {
                NavCircleButton("doc.text", "Open File") { nav?.push("file:" + AgentDockPaths.relative(path, model.cwd)) }
            }
        }
        val diffs = rememberDiffs(file?.path.orEmpty(), sides)
        val look = rememberDiffLook()
        val scrolls = remember(sides) { sides.map { ScrollState(0) } }
        LazyColumn(
            Modifier.fillMaxSize(),
            contentPadding = PaddingValues(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, top = 12.dp, bottom = 12.dp + iosBottomInset),
        ) {
            diffs.forEachIndexed { i, diff -> diffItems("$i", diff, look, scrolls[i], top = if (i == 0) 0.dp else 12.dp) }
        }
    }
}

// MARK: - Git

@Composable
private fun DockGit(model: AgentDockModel) {
    val scope = rememberCoroutineScope()
    var discarding by remember { mutableStateOf<GitFile?>(null) }
    // As the desktop's Commit tab: read again every 5s while shown.
    LaunchedEffect(model.workspaceId) {
        while (isActive && model.workspaceId != null) {
            model.refreshGit()
            delay(5_000)
        }
    }
    val status = model.status
    val error = model.statusError
    when {
        !model.resolved -> Centered { Spinner() }
        model.workspaceMissing -> Centered {
            ContentUnavailable("No folder", "folder.badge.questionmark", "This agent's folder isn't on the computer.")
        }
        status != null && !status.isRepo -> Centered { ContentUnavailable("Not a git repository", "arrow.triangle.branch") }
        status != null -> GitList(model, status) { discarding = it }
        error != null -> Centered { ContentUnavailable("Couldn't read git", "exclamationmark.triangle", error) }
        else -> Centered { Spinner() }
    }
    discarding?.let { f ->
        DiscardConfirm(f, { discarding = null }) { scope.launch { model.discard(f) } }
    }
}

@Composable
private fun DiscardConfirm(f: GitFile, onDismiss: () -> Unit, onDiscard: () -> Unit) {
    IosConfirmationDialog(
        L10n.tr("Discard changes to ${f.name}?"),
        if (f.status == GitFile.Status.Untracked) "The file will be deleted. This can't be undone." else "This can't be undone.",
        listOf(
            AlertButton("Discard Changes", AlertButton.Role.Destructive) {
                Haptics.notify(Haptics.Notify.Warning)
                onDiscard()
            },
            AlertButton("Cancel", AlertButton.Role.Cancel),
        ),
        onDismiss = onDismiss,
    )
}

/** Calm at a glance, as iOS (the user, of the first cut: "这个页面太丑了"):
 *  the branch on one quiet line, the commit field only once something is
 *  staged — a composer with its button inside — and the files as single
 *  lines led by git's letter. */
@Composable
private fun GitList(model: AgentDockModel, status: GitStatus, onDiscard: (GitFile) -> Unit) {
    DockList({ model.refreshGit() }) {
        item("branch") { BranchRow(model, status) }
        if (status.staged.isNotEmpty() || model.message.isNotEmpty()) item("commit") { CommitBox(model, status) }
        if (status.isClean) {
            item("clean") {
                T(
                    "No uncommitted changes", IosFont.subheadline, Sys.secondaryLabel,
                    Modifier.fillMaxWidth().padding(vertical = 28.dp), align = androidx.compose.ui.text.style.TextAlign.Center,
                )
            }
        }
        if (status.conflicted.isNotEmpty()) gitSection(model, "Conflicts", status.conflicted, null, onDiscard)
        if (status.staged.isNotEmpty()) gitSection(model, "Staged Changes", status.staged, "Unstage All" to { model.unstageAll() }, onDiscard)
        if (status.unstaged.isNotEmpty()) gitSection(model, "Changes", status.unstaged, "Stage All" to { model.stageAll() }, onDiscard)
        if (model.commits.isNotEmpty()) {
            item("commits") { SectionHeader("Commits") }
            items(model.commits, key = { "c:" + it.hash }) { c ->
                Row(
                    Modifier.fillMaxWidth().heightIn(min = 36.dp).padding(horizontal = Theme.Spacing.gutter),
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    T(c.subject, IosFont.subheadline, Sys.label, Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis)
                    c.date?.let { T(me.yetone.alma.threads.relative(it.toEpochMilli()), IosFont.caption, Sys.tertiaryLabel, maxLines = 1) }
                    T(c.shortHash, IosFont.caption.copy(fontFamily = Mono), Sys.tertiaryLabel, maxLines = 1)
                }
            }
        }
    }
}

@Composable
private fun SectionHeader(title: String, count: Int? = null, action: Pair<String, () -> Unit>? = null, actionEnabled: Boolean = true) {
    Row(
        Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter).padding(top = 16.dp, bottom = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        T(title, IosFont.footnote.semibold, Sys.secondaryLabel, maxLines = 1)
        if (count != null) T("$count", IosFont.footnote.semibold, Sys.tertiaryLabel, maxLines = 1)
        Spacer(Modifier.weight(1f))
        if (action != null) {
            T(
                action.first, IosFont.footnote.medium, if (actionEnabled) Theme.accent else Sys.tertiaryLabel, maxLines = 1,
                modifier = Modifier.pressable(actionEnabled) {
                    Haptics.selection()
                    action.second()
                },
            )
        }
    }
}

private fun LazyListScope.gitSection(
    model: AgentDockModel,
    title: String,
    files: List<GitFile>,
    all: Pair<String, suspend () -> Unit>?,
    onDiscard: (GitFile) -> Unit,
) {
    item("h:$title") {
        val scope = rememberCoroutineScope()
        SectionHeader(title, files.size, all?.let { (t, op) -> t to { scope.launch { op() }; Unit } }, "all" !in model.busy)
    }
    items(files, key = { it.id }) { f -> GitRow(model, f, onDiscard) }
}

@Composable
private fun GitRow(model: AgentDockModel, f: GitFile, onDiscard: (GitFile) -> Unit) {
    val nav = LocalNav.current
    val scope = rememberCoroutineScope()
    val gitFiles = LocalDockGitFiles.current
    var menu by remember { mutableStateOf(false) }
    val stage = { scope.launch { model.stage(f) }; Unit }
    val unstage = { scope.launch { model.unstage(f) }; Unit }
    Box {
        SwipeRow(
            leading = listOf(
                if (f.staged) SwipeAction("Unstage", "minus", Sys.orange, unstage)
                else SwipeAction("Stage", "plus", Sys.green, stage),
            ),
            trailing = if (f.staged) emptyList() else listOf(SwipeAction("Discard", "arrow.uturn.backward", Sys.red) { onDiscard(f) }),
            fullSwipe = false,
        ) {
            // One line: git's letter, the name, then its folder; no chevron.
            Row(
                Modifier.fillMaxWidth()
                    .pressableRow(onLongClick = {
                        Haptics.impact(Haptics.Impact.Medium)
                        menu = true
                    }) {
                        gitFiles[f.id] = f
                        nav?.push(AgentDockRoutes.git(f))
                    }
                    .background(Theme.Surface.background)
                    .heightIn(min = 40.dp)
                    .padding(horizontal = Theme.Spacing.gutter),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Box(Modifier.width(16.dp), contentAlignment = Alignment.Center) {
                    if (f.id in model.busy) Spinner(13.dp) else GitStatusLetter(f)
                }
                T(f.name, IosFont.subheadline, Sys.label, maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
                if (f.folder.isNotEmpty()) {
                    T(f.folder, IosFont.footnote, Sys.tertiaryLabel, Modifier.weight(1f, fill = false), maxLines = 1, overflow = TextOverflow.StartEllipsis)
                }
                Spacer(Modifier.weight(1f))
            }
        }
        IosMenu(
            menu, { menu = false },
            if (f.staged) listOf(MenuItem("Unstage", "minus") { unstage() })
            else listOf(
                MenuItem("Stage", "plus") { stage() },
                MenuItem("Discard Changes", "arrow.uturn.backward", destructive = true) { onDiscard(f) },
            ),
        )
    }
}

/** git's one letter for what happened to the file, in its colour. */
@Composable
private fun GitStatusLetter(f: GitFile) {
    val color = when (f.status) {
        GitFile.Status.Added, GitFile.Status.Untracked -> me.yetone.alma.artifacts.Diff.addedText.value
        GitFile.Status.Deleted -> me.yetone.alma.artifacts.Diff.removedText.value
        GitFile.Status.Renamed, GitFile.Status.Copied -> Theme.accent
        GitFile.Status.Modified -> Theme.Status.waiting
    }
    T(f.letter, IosFont.footnote.semibold.copy(fontFamily = Mono), color, Modifier.widthIn(min = 16.dp), maxLines = 1)
}

@Composable
private fun BranchRow(model: AgentDockModel, status: GitStatus) {
    val scope = rememberCoroutineScope()
    var menu by remember { mutableStateOf(false) }
    Row(
        Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter).padding(bottom = 4.dp).heightIn(min = 32.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        // The branch takes all the room the buttons leave; two weights
        // would split it and cut a short name in half.
        Row(Modifier.weight(1f), horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
            Sym("arrow.triangle.branch", IosFont.caption.semibold, Sys.tertiaryLabel)
            T(status.branch ?: "No branch", IosFont.subheadline.medium, Sys.label, Modifier.weight(1f, fill = false), maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
            if (status.ahead > 0 || status.behind > 0) {
                val parts = buildList {
                    if (status.ahead > 0) add("↑${status.ahead}")
                    if (status.behind > 0) add("↓${status.behind}")
                }
                T(parts.joinToString(" "), IosFont.caption.copy(fontFeatureSettings = "tnum"), Sys.tertiaryLabel, maxLines = 1)
            }
        }
        when {
            "push" in model.busy || "pull" in model.busy || "fetch" in model.busy -> Spinner(16.dp)
            status.behind > 0 -> DockPill("Pull", "arrow.down") { scope.launch { model.pull() } }
            status.ahead > 0 || (status.upstream == null && status.branch != null && model.commits.isNotEmpty()) ->
                DockPill("Push", "arrow.up") { scope.launch { model.push() } }
        }
        Box {
            Box(
                Modifier.size(28.dp).clip(CircleShape)
                    .semantics { contentDescription = L10n.tr("Sync") }
                    .pressable { menu = true },
                contentAlignment = Alignment.Center,
            ) { Sym("ellipsis", IosFont.footnote.semibold, Sys.secondaryLabel) }
            IosMenu(
                menu, { menu = false },
                listOf(
                    MenuItem("Pull", "arrow.down") { scope.launch { model.pull() } },
                    MenuItem(if (status.upstream == null) "Push and Set Upstream" else "Push", "arrow.up") { scope.launch { model.push() } },
                    MenuItem("Fetch", "arrow.triangle.2.circlepath") { scope.launch { model.fetch() } },
                ),
            )
        }
    }
}

/** `.buttonStyle(.bordered).controlSize(.small)` with an icon. */
@Composable
private fun DockPill(title: String, symbol: String, onClick: () -> Unit) {
    Row(
        Modifier.height(26.dp).clip(CircleShape).background(Theme.accent.copy(alpha = 0.12f))
            .pressable {
                Haptics.selection()
                onClick()
            }
            .padding(horizontal = 10.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Sym(symbol, IosFont.caption.bold, Theme.accent)
        T(title, IosFont.footnote.semibold, Theme.accent, maxLines = 1)
    }
}

/** The message as a composer, its AI and Commit buttons inside. */
@Composable
private fun CommitBox(model: AgentDockModel, status: GitStatus) {
    val scope = rememberCoroutineScope()
    val focus = LocalFocusManager.current
    val staged = status.staged.isNotEmpty()
    val generating = "generate" in model.busy
    val committing = "commit" in model.busy
    Row(
        Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter).padding(top = 4.dp, bottom = 8.dp)
            .clip(RoundedCornerShape(20.dp)).background(Theme.Surface.composer)
            .padding(start = 14.dp, end = 4.dp, top = 4.dp, bottom = 4.dp),
        verticalAlignment = Alignment.Bottom,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Box(Modifier.weight(1f).padding(vertical = 7.dp)) {
            if (model.message.isEmpty()) T("Commit message", IosFont.subheadline, Sys.tertiaryLabel, maxLines = 1)
            BasicTextField(
                model.message, { model.message = it },
                Modifier.fillMaxWidth().semantics { contentDescription = L10n.tr("Commit message") },
                enabled = !generating && !committing,
                textStyle = IosFont.subheadline.copy(color = if (generating) Sys.secondaryLabel else Sys.label),
                cursorBrush = SolidColor(Theme.accent),
                minLines = 1,
                maxLines = 6,
                keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences),
            )
        }
        val canGenerate = staged && !generating && !committing
        Box(
            Modifier.size(32.dp)
                .semantics { contentDescription = L10n.tr("Generate commit message with AI") }
                .pressable(canGenerate) {
                    Haptics.selection()
                    scope.launch { model.generateMessage() }
                },
            contentAlignment = Alignment.Center,
        ) {
            if (generating) Spinner(14.dp)
            else Sym("sparkles", IosFont.subheadline.medium, if (staged) Theme.accent else Sys.tertiaryLabel)
        }
        val on = model.canCommit || committing
        Box(
            Modifier.size(32.dp).clip(CircleShape)
                .background(if (on) Theme.accent else Sys.separator.copy(alpha = 0.6f))
                .semantics { contentDescription = L10n.tr("Commit") }
                .pressable(model.canCommit) {
                    focus.clearFocus()
                    scope.launch { if (model.commit()) Haptics.notify(Haptics.Notify.Success) }
                },
            contentAlignment = Alignment.Center,
        ) {
            if (committing) Spinner(13.dp, Theme.Palette.primaryForeground)
            else Sym("checkmark", IosFont.footnote.bold, if (on) Theme.Palette.primaryForeground else Sys.tertiaryLabel)
        }
    }
}

/** Lines drawn of a git diff; past it a line says how many more. */
/** A file's diff in git, with staging at hand. */
@Composable
private fun DockGitDiff(model: AgentDockModel, file: GitFile) {
    val nav = LocalNav.current
    val scope = rememberCoroutineScope()
    var diff by remember(file.id) { mutableStateOf<DiffBlocks?>(null) }
    var error by remember(file.id) { mutableStateOf<String?>(null) }
    var discarding by remember { mutableStateOf(false) }
    var menu by remember { mutableStateOf(false) }
    LaunchedEffect(file.id) {
        try {
            val text = model.diff(file)
            diff = withContext(Dispatchers.Default) { diffBlocks(UnifiedDiff.rows(text)) }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            error = ErrorText.of(e, e.toString())
        }
    }
    Column(Modifier.fillMaxSize().background(Theme.Surface.background)) {
        DockPageBar(file.name, null, null) {
            if (!file.staged) {
                Box {
                    NavCircleButton("ellipsis", "More") { menu = true }
                    IosMenu(
                        menu, { menu = false },
                        listOf(MenuItem("Discard Changes", "arrow.uturn.backward", destructive = true) { discarding = true }),
                    )
                }
            }
            NavTextButton(if (file.staged) "Unstage" else "Stage") {
                Haptics.selection()
                scope.launch {
                    if (file.staged) model.unstage(file) else model.stage(file)
                    nav?.pop()
                }
            }
        }
        val d = diff
        val err = error
        val look = rememberDiffLook()
        val sideways = rememberScrollState()
        when {
            d != null && d.blocks.isNotEmpty() -> LazyColumn(
                Modifier.fillMaxSize(),
                contentPadding = PaddingValues(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, top = 12.dp, bottom = 12.dp + iosBottomInset),
            ) { diffItems("d", d, look, sideways) }
            d != null -> Centered { ContentUnavailable("No changes to show", "doc", "It may be a binary file.") }
            err != null -> Centered { ContentUnavailable("Couldn't load the diff", "exclamationmark.triangle", err) }
            else -> Centered { Spinner() }
        }
    }
    if (discarding) {
        DiscardConfirm(file, { discarding = false }) {
            scope.launch {
                model.discard(file)
                nav?.pop()
            }
        }
    }
}

// MARK: - Outputs

/** The files the chat made, by day, and a picker for a subagent's own. */
@Composable
private fun DockOutputs(model: AgentDockModel) {
    val main = model.outputs(model.items)
    val picked = main.subagents.firstOrNull { it.id == model.pickedSubagent }
    val subItems = model.subagent?.items ?: emptyList()
    val files = if (picked == null) main.files else remember(subItems) { HerdrOutputs(subItems, model.cwd).files }
    LaunchedEffect(model.pickedSubagent) {
        val sub = model.subagent
        if (model.pickedSubagent != null && sub != null) sub.run(model.backend)
    }
    DockList({ model.loadHistory() }) {
        if (main.subagents.isNotEmpty()) {
            item("picker") {
                Box(Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter).padding(top = 2.dp, bottom = 4.dp)) {
                    OutputsPicker(model, main.subagents, picked)
                }
            }
        }
        if (files.isEmpty()) {
            item("empty") { OutputsEmpty(model, picked) }
        } else {
            for ((day, group) in HerdrOutputs.days(files)) {
                item("d:$day") {
                    T(
                        dayTitle(day), IosFont.footnote.semibold, Sys.secondaryLabel,
                        Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter).padding(top = 16.dp, bottom = 6.dp),
                        maxLines = 1,
                    )
                }
                items(group, key = { "f:$day:" + it.path }) { f ->
                    OutputRow(model, f, picked?.id)
                    RowSeparator()
                }
            }
        }
    }
}

private fun dayTitle(day: LocalDate?): String {
    if (day == null) return "Earlier"
    val today = LocalDate.now(ZoneId.systemDefault())
    return when (day) {
        today -> "Today"
        today.minusDays(1) -> "Yesterday"
        else -> {
            val locale = Locale.getDefault()
            val pattern = android.text.format.DateFormat.getBestDateTimePattern(locale, "EEEEMMMd")
            day.format(DateTimeFormatter.ofPattern(pattern, locale))
        }
    }
}

@Composable
private fun OutputsPicker(model: AgentDockModel, subs: List<HerdrOutputs.Subagent>, picked: HerdrOutputs.Subagent?) {
    var open by remember { mutableStateOf(false) }
    Box {
        Row(
            Modifier.height(32.dp).clip(CircleShape).background(Theme.Surface.composer)
                .semantics { contentDescription = L10n.tr("Show outputs of") }
                .pressable { open = true }
                .padding(horizontal = 12.dp),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if (picked?.running == true) Spinner(12.dp)
            T(picked?.title ?: "Main", IosFont.subheadline.semibold, Sys.label, Modifier.widthIn(max = 240.dp), maxLines = 1)
            Sym("chevron.up.chevron.down", IosFont.caption2.semibold, Sys.tertiaryLabel)
        }
        IosMenu(
            open, { open = false },
            listOf(MenuItem("Main", checked = picked == null) { model.pick(null) }) +
                subs.map { s ->
                    MenuItem(
                        s.title,
                        when {
                            s.running -> "circle.dotted"
                            s.failed -> "xmark.circle"
                            else -> "person.crop.circle"
                        },
                        checked = s.id == picked?.id,
                        subtitle = s.kind,
                    ) { model.pick(s.id) }
                },
        )
    }
}

@Composable
private fun OutputsEmpty(model: AgentDockModel, picked: HerdrOutputs.Subagent?) {
    val sub = model.subagent
    val result = picked?.tool?.result
    when {
        picked != null && sub != null && sub.phase is AgentSubagentModel.Phase.Loading && sub.items.isEmpty() ->
            Box(Modifier.fillMaxWidth().padding(vertical = 40.dp), contentAlignment = Alignment.Center) { Spinner() }
        // A subagent that wrote nothing: its answer is what it made.
        picked != null && picked.tool.done && !result.isNullOrEmpty() ->
            SelectionContainer(
                Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter).padding(top = 8.dp)
                    .clip(RoundedCornerShape(12.dp)).background(Theme.Surface.code).padding(12.dp),
            ) { androidx.compose.material3.Text(result, style = IosFont.subheadline, color = Sys.label) }
        !model.historyLoaded && picked == null ->
            Box(Modifier.fillMaxWidth().padding(vertical = 40.dp), contentAlignment = Alignment.Center) { Spinner() }
        else -> Box(Modifier.fillMaxWidth().padding(top = 80.dp), contentAlignment = Alignment.Center) {
            ContentUnavailable("No files yet", "tray", "Files the agent writes, edits or sends show up here.")
        }
    }
}

@Composable
private fun OutputRow(model: AgentDockModel, f: HerdrOutputs.File, subagent: String?) {
    val nav = LocalNav.current
    val folder = AgentDockPaths.relative(AgentDockPaths.parent(f.path), model.cwd)
    val trailing: @Composable () -> Unit = {
        if (f.changed && (f.added > 0 || f.removed > 0)) DiffCount(f.added, f.removed, IosFont.footnote)
        else if (f.sent) Sym("paperplane", IosFont.footnote, Sys.tertiaryLabel)
    }
    when {
        AgentDockPaths.isInside(f.path, model.cwd) ->
            DockFileRow(f.name, folder, onClick = { nav?.push("file:" + AgentDockPaths.relative(f.path, model.cwd)) }, trailing = trailing)
        f.sent -> SentOutputRow(model, f, folder)
        f.changed ->
            DockFileRow(f.name, folder, onClick = { nav?.push(AgentDockRoutes.changes(f.path, subagent)) }, trailing = trailing)
        else -> DockFileRow(f.name, folder, trailing = trailing)
    }
}

/** A file sent from outside the chat's folder: a tap fetches it from the
 *  pane's computer and opens it. */
@Composable
private fun SentOutputRow(model: AgentDockModel, f: HerdrOutputs.File, folder: String) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var busy by remember(f.path) { mutableStateOf(false) }
    var error by remember(f.path) { mutableStateOf<String?>(null) }
    DockFileRow(
        f.name, error ?: folder,
        onClick = {
            if (busy) return@DockFileRow
            busy = true
            error = null
            scope.launch {
                try {
                    val route = HerdrSent.url(model.paneID, f.path)
                    HerdrSent.open(context, HerdrSent.downloadFrom(context, model.backend, route, f.path))
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Throwable) {
                    error = if (e is AgentError) e.message else ErrorText.of(e, "Couldn't open")
                    Haptics.notify(Haptics.Notify.Error)
                }
                busy = false
            }
        },
    ) {
        if (busy) Spinner(16.dp) else Sym("paperplane", IosFont.footnote, Sys.tertiaryLabel)
    }
}
