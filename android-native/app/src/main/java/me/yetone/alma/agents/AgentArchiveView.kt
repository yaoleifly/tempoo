// The archived chats: tabs the user archived. A tap opens one again; Forget
// takes it off the list. The computer never archives a chat by itself
// (postmortem/356): an idle one goes to sleep and keeps its tab.

package me.yetone.alma.agents

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.*
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Haptics

@Composable
fun ArchivedChatsView(workspaceID: String? = null) {
    val app = LocalApp.current ?: return
    val nav = LocalNav.current
    val computer = LocalHerdrComputer.current
    val agents = app.agents(computer)
    val scope = rememberCoroutineScope()
    var loadError by remember { mutableStateOf<String?>(null) }
    /** An alert's title and message. */
    var failure by remember { mutableStateOf<Pair<String, String>?>(null) }
    /** The chat being opened again. */
    var reopening by remember { mutableStateOf<String?>(null) }
    /** The chats Forget All asks about, while it asks. */
    var confirmForgetAll by remember { mutableStateOf<List<ArchivedChat>?>(null) }
    var query by remember { mutableStateOf("") }
    var hits by remember { mutableStateOf(ArchiveHits()) }
    var searching by remember { mutableStateOf(false) }

    suspend fun load() {
        try {
            agents?.loadArchive()
            loadError = null
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            loadError = ErrorText.of(e, e.toString())
        }
    }
    DisposableEffect(agents) {
        agents?.archiveShown = true
        onDispose { agents?.archiveShown = false }
    }
    LaunchedEffect(agents) { load() }

    fun reopen(chat: ArchivedChat) {
        val model = agents ?: return
        if (reopening != null) return
        Haptics.impact(Haptics.Impact.Light)
        reopening = chat.id
        scope.launch {
            try {
                val pane = model.reopen(chat)
                if (pane != null && nav != null) {
                    // The chat takes this page's place: Back goes to the list it is in now.
                    val ids = nav.ids
                    if (ids.lastOrNull()?.let(AgentRoute::isArchived) == true) nav.set(ids.dropLast(1) + AgentRoute.pane(HerdrScope.scoped(pane, computer))) else nav.push(AgentRoute.pane(HerdrScope.scoped(pane, computer)))
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                failure = "Couldn't reopen the chat" to ErrorText.of(e, e.toString())
            } finally {
                reopening = null
            }
        }
    }

    fun forget(chat: ArchivedChat) {
        val model = agents ?: return
        Haptics.selection()
        scope.launch {
            try {
                model.forget(chat)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                failure = "Couldn't forget the chat" to ErrorText.of(e, e.toString())
            }
        }
    }

    fun forgetAll(chats: List<ArchivedChat>) {
        val model = agents ?: return
        Haptics.selection()
        scope.launch {
            try {
                model.forgetAll(chats)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                failure = "Couldn't forget the chats" to ErrorText.of(e, e.toString())
            }
        }
    }

    val archive = agents?.archive
    val snapshot = agents?.snapshot ?: HerdrSnapshot.empty
    val space = workspaceID?.let { snapshot.workspace(it) }
    val all = remember(archive, space, snapshot) { archive?.let { archiveGroups(it.chats, space, snapshot) }.orEmpty() }
    val listed = all.flatMap { it.chats }
    val asked = query.trim()
    val groups = remember(all, asked, hits) { foundInArchive(all, asked, hits.said, workspaces = space == null) }
    // The names filter as you type; what was said is asked of the computer
    // once typing pauses.
    LaunchedEffect(asked, agents, archive != null) {
        if (asked.length < 2 || agents == null || archive == null) {
            hits = ArchiveHits()
            searching = false
            return@LaunchedEffect
        }
        hits = hits.still(asked)
        searching = true
        delay(300)
        hits = agents.searchArchive(asked, listed.map { it.id })
        searching = false
    }
    AgentListPage(
        title = space?.title ?: "Archived",
        onRefresh = { scope.launch { load() } },
        trailing = {
            // Every chat the page lists at once, after asking (Discord: 许浩然).
            // Not in a search: it would be the found ones, or all of them.
            if (listed.isNotEmpty() && asked.isEmpty()) {
                NavCircleButton("trash", "Forget All", enabled = reopening == null) { confirmForgetAll = listed }
            }
        },
        overlay = {
            if (archive == null) {
                val e = loadError
                if (e == null) Spinner() else ContentUnavailable("Couldn't load archived chats", "exclamationmark.triangle", e)
            } else if (asked.isNotEmpty() && all.isNotEmpty() && groups.isEmpty()) {
                if (searching) ArchiveSearching() else ContentUnavailable("No results", "magnifyingglass", hits.unread?.note)
            }
        },
        bottomBar = if (listed.size < ARCHIVE_SEARCH_FROM && query.isEmpty()) null else ({
            SearchField(
                query, { query = it }, hidesKeyboard = true,
                modifier = Modifier.align(Alignment.BottomCenter)
                    .windowInsetsPadding(WindowInsets.ime.union(iosBottomInsets))
                    .padding(horizontal = 16.dp, vertical = 8.dp),
            )
        }),
    ) {
        if (archive == null) return@AgentListPage
        item("top") { Spacer(Modifier.height(18.dp)) }
        if (all.isEmpty()) {
            item("none") {
                IosSection { IosRow(separator = false) { T("No archived chats", IosFont.body, Sys.secondaryLabel) } }
            }
        }
        // Each workspace's chats under its heading; one workspace's page
        // has it in the title.
        for (group in groups) {
            if (space == null) {
                item("head-" + group.key) {
                    // A workspace's name is the user's: drawn as is, not translated.
                    Raw(group.label, IosFont.headline, Theme.Text.primary, Modifier.animateItem().padding(start = 32.dp, end = 32.dp, bottom = 10.5.dp, top = 8.5.dp))
                }
            }
            val chats = group.chats
            chats.forEachIndexed { i, chat ->
                item("chat-" + chat.id) {
                val first = i == 0
                val last = i == chats.lastIndex
                val shape = RoundedCornerShape(
                    topStart = if (first) 26.dp else 0.dp, topEnd = if (first) 26.dp else 0.dp,
                    bottomStart = if (last) 26.dp else 0.dp, bottomEnd = if (last) 26.dp else 0.dp,
                )
                Column(Modifier.animateItem().fillMaxWidth().padding(horizontal = 16.dp).padding(bottom = if (last) 18.dp else 0.dp)) {
                    Box(Modifier.fillMaxWidth().clip(shape)) {
                        ArchivedRow(chat, separator = !last, busy = reopening == chat.id, snippet = if (asked.isEmpty()) null else hits.said[chat.id], query = asked, reopen = { reopen(chat) }, forget = { forget(chat) })
                    }
                }
                }
            }
        }
        // What is still being read, or wasn't, under what was found.
        if (asked.isNotEmpty() && groups.isNotEmpty()) {
            val note = hits.unread?.note
            if (searching) {
                item("searching") { Box(Modifier.fillMaxWidth().padding(vertical = 8.dp), contentAlignment = Alignment.Center) { ArchiveSearching() } }
            } else if (note != null) {
                item("note") { T(note, IosFont.footnote, Sys.secondaryLabel, Modifier.fillMaxWidth().padding(horizontal = 32.dp, vertical = 8.dp), align = TextAlign.Center) }
            }
        }
    }

    confirmForgetAll?.let { chats ->
        IosAlert(
            "Forget ${chats.size} archived chats?", "Their sessions stay on the computer.",
            listOf(
                AlertButton("Cancel", AlertButton.Role.Cancel),
                AlertButton("Forget All", AlertButton.Role.Destructive) { forgetAll(chats) },
            ),
            onDismiss = { confirmForgetAll = null },
        )
    }
    failure?.let { (title, message) ->
        IosAlert(title, message, listOf(AlertButton("OK", AlertButton.Role.Cancel)), onDismiss = { failure = null })
    }
}

@Composable
private fun ArchiveSearching() {
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        Spinner()
        T("Searching…", IosFont.subheadline, Theme.Text.secondary)
    }
}

/** A chat on the list: what it was about, its workspace and when it was archived. */
@Composable
private fun ArchivedRow(chat: ArchivedChat, separator: Boolean, busy: Boolean, snippet: String?, query: String, reopen: () -> Unit, forget: () -> Unit) {
    var menu by remember { mutableStateOf(false) }
    val anchor = rememberContextMenuAnchor()
    val fill = LocalSectionFill.current ?: Theme.Surface.cell
    Box(Modifier.contextMenuAnchor(anchor)) {
        SwipeRow(trailing = listOf(SwipeAction("Forget", "trash", Sys.red, forget)), fullSwipe = false) {
            Box(Modifier.background(fill)) {
                IosRow(onClick = reopen, onLongClick = { Haptics.impact(Haptics.Impact.Light); menu = true }, separator = separator) {
                    ArchivedLines(chat, busy, snippet, query)
                }
            }
        }
        IosContextMenu(
            menu, { menu = false },
            listOf(
                MenuItem("Reopen", "arrow.uturn.backward", action = reopen),
                MenuItem("Forget", "trash", destructive = true, action = forget),
            ),
            anchor, previewBackground = fill,
        ) {
            Row(Modifier.fillMaxSize().padding(horizontal = 16.dp), verticalAlignment = Alignment.CenterVertically) { ArchivedLines(chat, busy, snippet, query) }
        }
    }
}

@Composable
private fun RowScope.ArchivedLines(chat: ArchivedChat, busy: Boolean, snippet: String? = null, query: String = "") {
    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Raw(chat.displayName, IosFont.body, Theme.Text.primary)
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            AgentGlyph(chat.agent, Sys.secondaryLabel)
            val time = me.yetone.alma.threads.relative(chat.archivedAt)
            // The workspace is the heading above it, or the page's title.
            Raw(time, IosFont.footnote, Sys.secondaryLabel)
        }
        // What was said in it that the search matched.
        if (snippet != null) {
            Text(markedSnippet(snippet, query, Theme.Text.primary), color = Sys.secondaryLabel, style = IosFont.footnote, maxLines = 2, overflow = TextOverflow.Ellipsis)
        }
    }
    if (busy) {
        Spacer(Modifier.width(8.dp))
        Spinner()
    }
}

/** User text, drawn as is: never looked up in the UI language's table. */
@Composable
private fun Raw(text: String, style: TextStyle, color: Color, modifier: Modifier = Modifier) =
    Text(text, modifier, color = color, style = style, maxLines = 1, overflow = TextOverflow.Ellipsis)
