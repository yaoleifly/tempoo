package me.yetone.alma.chat

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.DpOffset
import androidx.compose.ui.unit.dp
import me.yetone.alma.support.Haptics
import me.yetone.alma.design.medium
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosMenu
import me.yetone.alma.design.MenuItem
import me.yetone.alma.design.ModelMark
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.pressable
import me.yetone.alma.design.rememberMenuToggle
import me.yetone.alma.support.L10n

/** The tools row under a conversation's field, as on the desktop and iOS's
 *  ComposerTools.swift: +, More, reasoning effort, the model, then the
 *  context ring beside send (Discord: Alex). Each is a quiet glyph or a short
 *  label; only send is filled. */
object ComposerTools {
    val size = 32.dp
    val sendSize = 38.dp
}

internal val toolInk @Composable get() = Theme.Personal.ink.copy(alpha = 0.75f)

/** A tools-row button's face: a glyph or a short label, ink at rest. */
@Composable
internal fun ToolFace(modifier: Modifier, label: String, onClick: () -> Unit, content: @Composable RowScope.() -> Unit) {
    Row(
        modifier.defaultMinSize(ComposerTools.size, ComposerTools.size)
            .pressable(scale = 0.97f, dim = 0.7f) { Haptics.selection(); onClick() }
            .semantics { contentDescription = label }
            .padding(horizontal = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp, Alignment.CenterHorizontally),
    ) { content() }
}

// The row sits at the bottom of the screen: its menus open above it.
internal val aboveTools = DpOffset(0.dp, (-40).dp)

/** More: what the conversation can do beyond a message, as the desktop's ⋯. */
@Composable
fun ComposerMoreButton(items: () -> List<MenuItem>, modifier: Modifier = Modifier) {
    val menu = rememberMenuToggle()
    Box(modifier) {
        ToolFace(Modifier, L10n.tr("More"), menu::toggle) { Sym("ellipsis", 18.dp, toolInk) }
        // Built only while open: the chat's items read the thread, and read
        // here each frame of a reply they kept the composer redoing itself.
        IosMenu(menu.open, menu::dismiss, if (menu.open) items() else emptyList(), offset = aboveTools, alignment = Alignment.BottomStart, focusable = false)
        // The menu leaves the keyboard its focus, so Back is ours to take:
        // without this it left the menu up and went back a page instead.
        BackHandler(enabled = menu.open) { menu.dismiss() }
    }
}

/** How hard the model thinks: the level in use, a menu of the model's levels.
 *  [selection] is null where nobody says which it is (an agent on an old computer).
 *  [onDefault]: no level at all can be picked too, in the first row (nearest the button). */
@Composable
fun ComposerEffortButton(
    levels: List<String>, selection: String?, onSelect: (String) -> Unit, modifier: Modifier = Modifier,
    onDefault: (() -> Unit)? = null,
) {
    val name = selection?.let { effortLabel(it) } ?: L10n.tr("Default")
    val menu = rememberMenuToggle()
    Box(modifier) {
        // Short of room (a long model name beside it), the glyph alone; the
        // menu still says the level (ComposerBarLayout.YIELDS).
        ToolFace(Modifier, L10n.tr("Reasoning effort, $name"), menu::toggle) {
            FitsOrGlyph(
                full = {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                        Sym("brain", 14.dp, toolInk)
                        T(name, IosFont.footnote.medium, toolInk, maxLines = 1)
                    }
                },
                glyph = { Sym("brain", 14.dp, toolInk) },
            )
        }
        IosMenu(
            menu.open, menu::dismiss,
            listOfNotNull(onDefault?.let { MenuItem(L10n.tr("Default"), checked = selection == null) { Haptics.selection(); it() } }) +
                levels.reversed().map { level ->
                    MenuItem(effortLabel(level), checked = level == selection) { Haptics.selection(); onSelect(level) }
                },
            offset = aboveTools, alignment = Alignment.BottomStart, width = 200.dp, focusable = false,
        )
        BackHandler(enabled = menu.open) { menu.dismiss() }
    }
}

/** The full face where it fits, else the glyph alone (iOS ViewThatFits). */
@Composable
private fun FitsOrGlyph(full: @Composable () -> Unit, glyph: @Composable () -> Unit) {
    Layout({ full(); glyph() }) { measurables, constraints ->
        val placeables = measurables.map { it.measure(Constraints()) }
        val shown = placeables.firstOrNull { it.width <= constraints.maxWidth } ?: placeables.last()
        layout(shown.width, shown.height) { shown.place(0, 0) }
    }
}

/** The model in use; a tap opens the picker. It stays in the tools row: a
 *  name too long for it wraps to a second line, after effort has given up
 *  its words (ComposerBarLayout.FLEXIBLE), and only past that ends in an
 *  ellipsis (X: @iamforu_). Under the name only what tells two of one name
 *  apart (`detail`); where a model comes from is the picker's to say — a
 *  "routing group" under the name, on a line of its own above the row, read
 *  as a stray (iOS ComposerModelButton). */
@Composable
fun ComposerModelButton(modelId: String?, title: String, detail: String?, onClick: () -> Unit, modifier: Modifier = Modifier) {
    ToolFace(modifier, L10n.tr("Model, ${listOfNotNull(title, detail).joinToString(", ")}"), onClick) {
        ModelMark(modelId)
        Column(Modifier.weight(1f, fill = false)) {
            if (detail == null) T(title, IosFont.footnote.medium, toolInk, maxLines = 2, overflow = TextOverflow.Ellipsis)
            else T(title, IosFont.footnote.medium, toolInk, maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
            if (detail != null) {
                T(detail, IosFont.caption2, Theme.Personal.ink.copy(alpha = 0.45f), maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
            }
        }
        Sym("chevron.down", 8.dp, Theme.Personal.ink.copy(alpha = 0.4f))
    }
}

/** How full the context window is: a ring, and the figure beside it once the
 *  window nears its end (as on the desktop). A tap says the numbers, then
 *  [extra] (an agent's Compact context). */
@Composable
fun ComposerContextRing(usage: ContextUsage, modifier: Modifier = Modifier, extra: List<MenuItem> = emptyList()) {
    val menu = rememberMenuToggle()
    val tint = when {
        usage.percent >= 90 -> Theme.Status.failed
        usage.percent >= 70 -> Theme.Status.waiting
        else -> Theme.Personal.ink.copy(alpha = 0.6f)
    }
    Box(modifier) {
        Row(
            Modifier.defaultMinSize(ComposerTools.size, ComposerTools.size)
                .pressable(scale = 0.97f, dim = 0.7f) { menu.toggle() }
                .semantics { contentDescription = L10n.tr("Context ${usage.shown}% full") }
                .padding(horizontal = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(4.dp, Alignment.CenterHorizontally),
        ) {
            Canvas(Modifier.size(14.dp)) {
                val w = 2.dp.toPx()
                val inset = w / 2
                val box = androidx.compose.ui.geometry.Size(size.width - w, size.height - w)
                drawArc(tint.copy(alpha = tint.alpha * 0.2f), 0f, 360f, false, Offset(inset, inset), box, style = Stroke(w))
                val sweep = (usage.percent.coerceIn(0.0, 100.0) / 100 * 360).toFloat()
                drawArc(tint, -90f, sweep, false, Offset(inset, inset), box, style = Stroke(w, cap = StrokeCap.Round))
            }
            if (usage.shown >= 70) T("${usage.shown}%", IosFont.caption.medium.copy(fontFeatureSettings = "tnum"), tint, maxLines = 1)
        }
        IosMenu(
            menu.open, menu::dismiss,
            listOf(
                MenuItem.Header(
                    "Context: ${ContextUsage.tokens(usage.totalTokens)} / ${ContextUsage.tokens(usage.contextWindow)} tokens (${usage.shown}%)",
                ),
            ) + extra,
            offset = aboveTools, alignment = Alignment.BottomEnd, width = 240.dp, focusable = false,
        )
        BackHandler(enabled = menu.open) { menu.dismiss() }
    }
}
