// The top of the chat list: a strip of faces (Alma, the bots, the rooms)
// standing on the page, then Recents, Projects and GTD in a quiet line over
// the list they name. No cards, no rules, no fills. Mirrors
// iOS ChatHomeTop.swift.

package me.yetone.alma.threads

import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.LocalPinnableContainer
import androidx.compose.ui.layout.SubcomposeLayout
import androidx.compose.ui.layout.layout
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.DpOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import me.yetone.alma.design.*
import me.yetone.alma.personal.BotAvatarCircle
import me.yetone.alma.personal.BotRoom
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.L10n

internal object ChatHome {
    /** The page's left edge: the computer's name, the first face, the
     *  titles, the chats and the search field all start on it. */
    val margin = 20.dp
    /** One face's column, wider than the face: the first is moved left by
     *  the difference, to stand on the margin. */
    val faceColumn = 66.dp
    val face = 46.dp
    /** How far the list fades out under the titles that stay on top. */
    val fade = 10.dp

    /** What the list stands on: the ring round a face's dot is cut out of
     *  it, and the strip's ends fade into it. */
    @Immutable
    data class Look(val page: Color, val disc: Color, val ring: Color)
}

internal val LocalChatHomeLook = staticCompositionLocalOf<ChatHome.Look?> { null }

private val look: ChatHome.Look
    @Composable @ReadOnlyComposable
    get() = LocalChatHomeLook.current ?: ChatHome.Look(Theme.Surface.background, Theme.Personal.mascotDisc, Theme.Personal.hairline)

internal val FaceMark.color: Color
    @Composable @ReadOnlyComposable
    get() = when (this) {
        FaceMark.Waiting -> Theme.Status.waiting
        FaceMark.Unread -> Theme.Status.unread
        FaceMark.Working -> Theme.Status.working
    }

internal val FaceMark.spoken: String
    get() = when (this) {
        FaceMark.Waiting -> "Needs approval"
        FaceMark.Unread -> "Unread"
        FaceMark.Working -> "Working…"
    }

/** The strip: scrolls sideways past the column's edge, where it fades out
 *  instead of being cut. [order] is its faces' keys, first to last. */
@Composable
internal fun FaceStrip(order: List<String>, modifier: Modifier = Modifier, content: LazyListScope.() -> Unit) {
    val state = rememberLazyListState()
    // A face that moves to the front is seen: the list would keep the old
    // first one in place and scroll the new one out.
    var shown by remember { mutableStateOf(order) }
    SideEffect {
        if (shown == order) return@SideEffect
        shown = order
        if (!state.canScrollBackward) state.requestScrollToItem(0)
    }
    val page = look.page
    LazyRow(
        // Drawn over the faces, not cut out of a layer of them: Alma's figure
        // is a WebView, which a recorded layer can't hold.
        modifier.fillMaxWidth().drawWithContent {
            drawContent()
            val w = 24.dp.toPx()
            if (state.canScrollBackward) drawRect(Brush.horizontalGradient(listOf(page, page.copy(alpha = 0f)), 0f, w), size = Size(w, size.height))
            drawRect(Brush.horizontalGradient(listOf(page.copy(alpha = 0f), page), size.width - w, size.width),
                topLeft = Offset(size.width - w, 0f), size = Size(w, size.height))
        },
        state = state,
        contentPadding = PaddingValues(start = ChatHome.margin - (ChatHome.faceColumn - ChatHome.face) / 2, end = 12.dp, top = 10.dp, bottom = 14.dp),
        content = content,
    )
}

/** One face with its name under it. The button is the column, so the space
 *  between two faces is a part of them. Held, it opens its menu. */
@Composable
internal fun FaceButton(
    name: String,
    mark: FaceMark?,
    picked: Boolean,
    onClick: () -> Unit,
    /** The finger is down: its chat is made ready. */
    ready: () -> Unit = {},
    spoken: String = name,
    menu: @Composable (expanded: Boolean, dismiss: () -> Unit) -> Unit,
    face: @Composable () -> Unit,
) {
    var open by remember { mutableStateOf(false) }
    Box {
        FaceColumn(
            name, mark, strong = picked || mark == FaceMark.Unread || mark == FaceMark.Waiting,
            Modifier.beforeTap(ready)
                .pressable(scale = 0.95f, dim = 0.8f, onLongClick = { Haptics.impact(Haptics.Impact.Medium); open = true }) { Haptics.selection(); onClick() }
                .semantics(mergeDescendants = true) {
                    contentDescription = L10n.tr(spoken)
                    if (mark != null) stateDescription = L10n.tr(mark.spoken)
                    selected = picked
                },
            face,
        )
        menu(open) { open = false }
    }
}

@Composable
private fun FaceColumn(name: String, mark: FaceMark?, strong: Boolean, modifier: Modifier, face: @Composable () -> Unit) {
    Column(modifier.width(ChatHome.faceColumn), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(5.dp)) {
        Box(Modifier.size(50.dp, 48.dp), contentAlignment = Alignment.Center) {
            face()
            if (mark != null) FaceDot(mark, Modifier.align(Alignment.TopEnd))
        }
        T(name, faceName.copy(fontWeight = if (strong) FontWeight.Medium else FontWeight.Normal),
            if (strong) Theme.Text.primary else Theme.Text.secondary, Modifier.padding(horizontal = 3.dp), maxLines = 1)
    }
}

private val faceName @Composable get() = IosFont.caption.copy(fontSize = 11.5.sp).pitch(14.sp)

/** The dot at a face's corner, cut out of the page around it. */
@Composable
private fun FaceDot(mark: FaceMark, modifier: Modifier) {
    Box(modifier.offset(1.dp, (-2).dp).size(16.dp).background(look.page, CircleShape).padding(2.5.dp).background(mark.color, CircleShape))
}

/** A room: its members' faces together in one disc. */
@Composable
internal fun RoomFace(room: BotRoom) {
    val shown = room.members.take(3)
    Box(Modifier.size(ChatHome.face).background(look.disc, CircleShape), contentAlignment = Alignment.Center) {
        val size = if (shown.size == 1) 28.dp else 18.dp
        shown.forEachIndexed { i, m ->
            val at = facePlace(i, shown.size)
            BotAvatarCircle(avatar = m.avatar, colorHex = m.color, size = size, seed = m.slug, modifier = Modifier.offset(at.x, at.y))
        }
        if (shown.isEmpty()) T("#", IosFont.body.medium, Theme.Text.secondary, maxLines = 1)
    }
}

/** One in the middle, two side by side, three as a triangle. */
private fun facePlace(i: Int, of: Int): DpOffset = when (of) {
    1 -> DpOffset.Zero
    2 -> DpOffset(if (i == 0) (-10).dp else 10.dp, 0.dp)
    else -> when (i) {
        0 -> DpOffset(0.dp, (-9).dp)
        1 -> DpOffset((-9.5).dp, 6.5.dp)
        else -> DpOffset(9.5.dp, 6.5.dp)
    }
}

/** The strip's end: a new bot or a new room. A dot says that bots have
 *  proposed something, which its menu opens. */
@Composable
internal fun FaceAdd(proposals: Int, items: List<MenuItem>) {
    var open by remember { mutableStateOf(false) }
    Box {
        FaceColumn(
            "New", if (proposals > 0) FaceMark.Waiting else null, strong = false,
            Modifier.pressable(scale = 0.95f, dim = 0.8f) { Haptics.selection(); open = true }
                .semantics(mergeDescendants = true) { contentDescription = L10n.tr("New Bot or Room") }
                .testTag("threadsNewBot"),
        ) {
            Box(Modifier.size(ChatHome.face).border(1.dp, look.ring, CircleShape), contentAlignment = Alignment.Center) {
                Sym("plus", 17.dp, Theme.Text.secondary)
            }
        }
        IosMenu(open, { open = false }, items, offset = faceMenuOffset)
    }
}

/** A face's menu opens under its name, from its left edge. */
internal val faceMenuOffset = DpOffset(8.dp, 72.dp)

/** Keeps a list item made while it is scrolled away: Alma's figure takes too
 *  long to draw again each time she comes back. */
@Composable
internal fun KeepInStrip() {
    val container = LocalPinnableContainer.current
    DisposableEffect(container) {
        val pin = container?.pin()
        onDispose { pin?.release() }
    }
}

// MARK: Recents, Projects, GTD

private val titleSizes = listOf(15f to 18.dp, 15f * 0.86f to 16.dp, 15f * 0.72f to 13.dp, 15f * 0.6f to 10.dp)

/** The three layouts over the list. Every state has one size and one weight,
 *  so a switch moves nothing: only the ink changes. A step under the chats'
 *  own 16.5, as on iOS. */
@Composable
internal fun LayoutTitles(selection: ThreadsLayout, pick: (ThreadsLayout) -> Unit, ready: (ThreadsLayout) -> Unit, modifier: Modifier = Modifier, trailing: @Composable () -> Unit) {
    Row(modifier.fillMaxWidth().heightIn(min = 32.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        // A narrow column beside a page, or large text: smaller, whole.
        SubcomposeLayout(Modifier.weight(1f)) { c ->
            val free = Constraints(maxHeight = c.maxHeight)
            var i = 0
            var row = subcompose(0) { Titles(selection, titleSizes[0].first, titleSizes[0].second, pick, ready) }.first().measure(free)
            while (row.width > c.maxWidth && ++i < titleSizes.size) {
                val (size, gap) = titleSizes[i]
                row = subcompose(i) { Titles(selection, size, gap, pick, ready) }.first().measure(free)
            }
            layout(c.maxWidth, row.height) { row.place(0, 0) }
        }
        // Its room is there in every layout: where the titles have to be
        // smaller to fit beside it, they are so without it too.
        Box(Modifier.size(44.dp, 32.dp), contentAlignment = Alignment.CenterEnd) { trailing() }
    }
}

@Composable
private fun Titles(selection: ThreadsLayout, size: Float, gap: Dp, pick: (ThreadsLayout) -> Unit, ready: (ThreadsLayout) -> Unit) {
    // Each title's tap area reaches to the middle of the gap beside it.
    Row(Modifier.layoutBeyond(gap / 2)) {
        for (l in ThreadsLayout.entries) {
            val on = l == selection
            val ink by animateColorAsState(if (on) Theme.Text.primary else Theme.Text.unpicked, tween(150), label = "title")
            Box(
                Modifier.beforeTap { if (!on) ready(l) }.selectable(on, remember { MutableInteractionSource() }, indication = null, role = Role.Tab) {
                    if (!on) { Haptics.selection(); pick(l) }
                }.testTag("threadsLayout.${l.key}").padding(horizontal = gap / 2, vertical = 6.dp),
            ) {
                T(l.label, IosFont.subheadline.medium.copy(fontSize = size.sp).pitch((size * 1.22f).sp), ink, maxLines = 1)
            }
        }
    }
}

/** Stands [by] further out on the left than its place, and counts neither
 *  end's overhang in its width. */
private fun Modifier.layoutBeyond(by: Dp): Modifier = layout { m, c ->
    val p = m.measure(c)
    val over = by.roundToPx()
    layout((p.width - 2 * over).coerceAtLeast(0), p.height) { p.place(-over, 0) }
}

// MARK: Marks

// Eight dots clockwise from the top left, as cells of a 3 by 3 grid.
private val gridRound = intArrayOf(0, 1, 2, 5, 8, 7, 6, 3)
private const val GRID_TURN_NANOS = 900_000_000L

/** How strongly the dot [i] steps along the round is lit while the light is
 *  [head] steps along it. */
internal fun gridAlpha(i: Int, head: Float): Float {
    val behind = (head - i).mod(gridRound.size.toFloat())
    return maxOf(0.28f, 1f - behind * 0.17f)
}

/** A chat at work: nine dots, a light going round them. */
@Composable
internal fun WorkingGrid(modifier: Modifier = Modifier) {
    val at = rememberAmbient(Ambient.Fade, running = !LocalReduceMotion.current)
    val ink = Theme.Text.primary
    Canvas(modifier.size(14.dp)) {
        val head = (at.longValue % GRID_TURN_NANOS).toFloat() / GRID_TURN_NANOS * gridRound.size
        val r = 1.5.dp.toPx()
        val step = 5.5.dp.toPx()
        fun dot(cell: Int, alpha: Float) = drawCircle(
            ink, r, Offset(size.width / 2 + (cell % 3 - 1) * step, size.height / 2 + (cell / 3 - 1) * step), alpha = alpha * 0.8f)
        dot(4, 0.42f)
        gridRound.forEachIndexed { i, cell -> dot(cell, gridAlpha(i, head)) }
    }
}
