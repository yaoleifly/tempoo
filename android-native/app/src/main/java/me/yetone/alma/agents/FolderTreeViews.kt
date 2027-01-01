package me.yetone.alma.agents

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import me.yetone.alma.design.IosContextMenu
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.MenuItem
import me.yetone.alma.design.Motion
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.contextMenuAnchor
import me.yetone.alma.design.pressable
import me.yetone.alma.design.rememberContextMenuAnchor
import me.yetone.alma.design.semibold
import me.yetone.alma.support.Haptics

/** The folders folded in the Tree workspace style, per computer. */
internal const val FOLDED_FOLDERS_KEY = "agents.treeFolded"

/** The Alma leads folded or opened by hand, per computer. */
internal const val LEAD_FOLDS_KEY = "agents.leadFolds"

/** One row of the open folders, or of a section: a folder, an Alma chat
 *  whose agents come after it, or a chat. */
internal sealed interface TreeLine {
    val depth: Int

    /** `status`: what waits or works inside, said while it is folded. */
    data class Folder(val folder: FolderTree, val open: Boolean, val status: AgentStatus?, override val depth: Int) : TreeLine
    data class Chat(val tab: HerdrTab, override val depth: Int) : TreeLine

    /** `count`: how many work for it; `working`: one of them does while the row is folded. */
    data class Lead(val lead: AgentAlmaLead, val count: Int, val open: Boolean, val working: Boolean, val place: String, override val depth: Int) : TreeLine {
        /** Its chats can stand in several sections or folders, with a row in
         *  each: two items of one key end the app. */
        val key get() = "lead:$place:${lead.id}"
    }
}

/** How a run of chats is gathered under the Alma chats they work for. */
internal class LeadRows(
    private val snapshot: HerdrSnapshot,
    val over: Map<String, AgentAlmaLead>,
    /** The chat on screen beside the list, which stays in sight. */
    private val openTab: String?,
    val folded: (String) -> Boolean,
) {
    /** The rows of [tabs]: the chats of one lead together under its row, one
     *  step further in; folded, only the open one and one waiting on you.
     *  [place]: the section or folder they stand in. */
    fun lines(tabs: List<HerdrTab>, place: String, depth: Int = 0): List<TreeLine> = AgentAlmaLead.placed(tabs, over).flatMap { (lead, tabs) ->
        if (lead == null) return@flatMap tabs.map { TreeLine.Chat(it, depth) }
        val open = !folded(lead.id)
        val shown = if (open) tabs else tabs.filter { AgentKidFold.pinnedWhenParentFolded(it, snapshot, openTab) }
        val working = !open && tabs.any { tab -> snapshot.panes(tab).any { it.agentStatus == AgentStatus.Working } }
        listOf(TreeLine.Lead(lead, tabs.size, open, working, place, depth)) + shown.map { TreeLine.Chat(it, depth + 1) }
    }
}

/** The rows of the open folders, from the top. */
internal fun treeLines(tree: FolderTree, closed: Set<String>, snapshot: HerdrSnapshot, leads: LeadRows): List<TreeLine> {
    fun status(f: FolderTree): AgentStatus? {
        var best: AgentStatus? = null
        for (s in f.rows.map { id -> snapshot.tab(id)?.agentStatus } + f.folders.map { status(it) }) {
            if (s == AgentStatus.Blocked) return s
            if (s == AgentStatus.Working) best = s
        }
        return best
    }
    val out = mutableListOf<TreeLine>()
    fun add(f: FolderTree, depth: Int) {
        for (inside in f.folders) {
            val open = inside.key !in closed
            out += TreeLine.Folder(inside, open, if (open) null else status(inside), depth)
            if (open) add(inside, depth + 1)
        }
        out += leads.lines(f.rows.mapNotNull { snapshot.tab(it) }, "tree:" + f.key, depth)
    }
    add(tree, 0)
    return out
}

/** How far in each level stands. */
internal val FolderStep = AgentRowMetrics.mark

/** The folder's mark, whose middle the line down to its rows hangs from. */
private val FolderIcon = AgentRowMetrics.mark

/** The faint lines down from the folders a row is in, from edge to edge so
 *  that rows meet with no gap, and the row itself moved in under them. Drawn
 *  over it: a row paints its own background, right up to the last line. */
internal fun Modifier.inFolders(depth: Int, leadX: Dp, ink: Color): Modifier = if (depth == 0) this else drawWithContent {
    drawContent()
    val width = 1.dp.toPx()
    for (level in 0 until depth) {
        val at = (leadX + FolderStep * level + FolderIcon / 2).toPx()
        val x = if (layoutDirection == LayoutDirection.Rtl) size.width - at else at
        drawLine(ink, Offset(x, 0f), Offset(x, size.height), width)
    }
}.padding(start = FolderStep * depth)

/** A folder of the Tree workspace style, or an Alma chat over its agents: a
 *  tap opens or closes it; its menu is under a long press. */
@Composable
internal fun AgentFolderRow(
    name: String,
    symbol: String,
    count: Int,
    open: Boolean,
    status: AgentStatus?,
    margin: Dp,
    menuItems: List<MenuItem>,
    toggle: () -> Unit,
) {
    val turn by animateFloatAsState(if (open) 0f else -90f, tween(200, easing = Motion.enter), label = "folder")
    var menuShown by remember { mutableStateOf(false) }
    val anchor = rememberContextMenuAnchor()

    @Composable
    fun row(m: Modifier) = Row(
        m.fillMaxWidth()
            .semantics { stateDescription = if (open) "Expanded" else "Collapsed" }
            .padding(horizontal = margin, vertical = 13.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(AgentRowMetrics.gap),
    ) {
        Box(Modifier.width(FolderIcon), contentAlignment = Alignment.Center) {
            Sym(symbol, IosFont.subheadline, Theme.Text.secondary)
        }
        // Its own name, never the app's words.
        androidx.compose.material3.Text(
            name, Modifier.weight(1f), color = Theme.Text.primary, style = IosFont.subheadline.semibold,
            maxLines = 1, overflow = TextOverflow.MiddleEllipsis,
        )
        if (!open) {
            if (status == AgentStatus.Working) AgentWorkingIndicator() else if (status != null) AgentStatusDot(status)
            T("$count", IosFont.footnote.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary)
        }
        Sym("chevron.down", IosFont.caption2.semibold, Theme.Text.tertiary, Modifier.graphicsLayer { rotationZ = turn })
    }
    row(
        Modifier.contextMenuAnchor(anchor).pressable(
            scale = 1f,
            onLongClick = if (menuItems.isEmpty()) null else ({ Haptics.impact(Haptics.Impact.Light); menuShown = true }),
        ) { Haptics.selection(); toggle() },
    )
    if (menuItems.isNotEmpty()) IosContextMenu(menuShown, { menuShown = false }, menuItems, anchor) { row(Modifier) }
}
