// A sheet's sections (Files · Changes · Terminal …) in its navigation bar,
// between the bar's two buttons, where a title that says what the page under
// it already said took a row of its own. Where the labels don't fit there (a
// narrow phone, longer words, larger text) they stand in a row under the bar
// as they always did, and the title stays. As iOS (Design/SectionBar.swift).

package me.yetone.alma.design

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.unit.dp
import me.yetone.alma.support.L10n

/** What the sections need and what the bar has for them, in dp. */
internal object SectionBarFit {
    /** Clear of the words, each side of a segment. */
    private const val INSET = 6f
    /** Wider than this a segment is only further to reach. */
    private const val WIDEST = 88f
    /** NavBar's: its side padding, a circle button, the gap by the title. */
    private const val EDGE = 16f
    private const val BUTTON = 44f
    private const val GAP = 12f

    /** The segments are all as wide as the longest label asks for. */
    fun needed(count: Int, longest: Float): Float = count * (longest + 2 * INSET)

    private fun done(word: Float) = word + 32f

    /** Between the ⋯ button and Done, [word] its label's width. */
    fun room(page: Float, word: Float): Float =
        (page - 2 * EDGE - BUTTON - done(word) - 2 * GAP).coerceAtLeast(0f)

    /** All of the room, or on a wide page as much as is of use, in the
     *  middle of the bar. */
    fun width(count: Int, page: Float, word: Float): Float {
        val middle = page - 2 * EDGE - 2 * (maxOf(BUTTON, done(word)) + GAP)
        val most = count * WIDEST
        return if (most <= middle) most else room(page, word)
    }
}

@Composable
fun <T> SectionNavBar(
    title: String,
    sections: List<T>,
    selection: T,
    label: (T) -> String,
    onSelect: (T) -> Unit,
    onDone: () -> Unit,
    /** A longer label, for a segment with room for it. */
    detail: (T) -> String = label,
    leading: @Composable RowScope.() -> Unit,
) {
    val measurer = rememberTextMeasurer()
    val density = LocalDensity.current
    fun wide(text: String, style: TextStyle) =
        measurer.measure(L10n.tr(text), style, maxLines = 1, softWrap = false, density = density).size.width / density.density
    val font = IosFont.footnote.copy(fontWeight = FontWeight.SemiBold)
    val short = sections.map(label)
    val long = sections.map(detail)
    val needs = remember(short, font, density) { SectionBarFit.needed(short.size, short.maxOfOrNull { wide(it, font) } ?: 0f) }
    val needsLong = remember(long, font, density) { SectionBarFit.needed(long.size, long.maxOfOrNull { wide(it, font) } ?: 0f) }
    val doneFont = IosFont.body.copy(fontWeight = FontWeight.SemiBold)
    val word = remember(doneFont, density) { wide("Done", doneFont) }
    BoxWithConstraints(Modifier.fillMaxWidth().background(Theme.Surface.background)) {
        val page = maxWidth.value
        val inBar = needs <= SectionBarFit.room(page, word)
        Column {
            NavBar(
                title = {
                    if (inBar) {
                        val width = SectionBarFit.width(sections.size, page, word)
                        SegmentedPicker(sections, selection, if (needsLong <= width) detail else label, onSelect, Modifier.width(width.dp))
                    } else NavTitle(title)
                },
                leading = leading,
                trailing = { NavTextButton("Done", weight = FontWeight.SemiBold) { onDone() } },
            )
            if (!inBar) {
                Box(Modifier.padding(horizontal = Theme.Spacing.gutter).padding(top = 11.5.dp, bottom = 8.dp)) {
                    SegmentedPicker(sections, selection, detail, onSelect)
                }
            }
        }
    }
}
