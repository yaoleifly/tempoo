package me.yetone.alma.chat

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.pressable
import me.yetone.alma.design.semibold
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.L10n

/**
 * One tap folds or opens every activity segment of a turn — its tool calls
 * and its thinking, in every reply to a user message up to the next one
 * (Discord: lxcontract), as on iOS (TurnFold.swift). The thread keeps each
 * segment's fold (the reader's choice, null until one is made), so the user
 * message's button can set them all; each segment's own header still
 * toggles just itself. The button sits under the user message, so the
 * segments it folds are all below it and it stays where it was tapped.
 */
object TurnFold {
    /**
     * [waitsOnApproval]: a call waits on the reader's OK, so the segment stays open.
     * [openByDefault]: the turn still streams, so it shows open until folded,
     * unless the settings say otherwise ([FoldDefaults]).
     * [thinkingOnly]: it thought and called no tool.
     */
    data class Segment(val id: String, val waitsOnApproval: Boolean, val units: Int = 1, val openByDefault: Boolean = false, val thinkingOnly: Boolean = false)

    /** [anyOpen]: something of the turn shows open, so the tap folds it all. */
    class Control(val anyOpen: Boolean, val toggle: () -> Unit)

    /** A segment's fold key: the reply's id and its group's. */
    fun key(message: String, group: String): String = "$message/$group"

    /**
     * Any tool call or thinking block, a lone one included: a turn that did
     * something without the button read as a bug (Discord: lxcontract). A
     * reply of text alone has nothing to fold.
     */
    fun shows(segments: List<Segment>): Boolean = segments.any { it.units > 0 }

    /** What ActivitySegment shows: the reader's choice, else its default (open while the turn streams, or as the settings say). */
    fun isOpen(s: Segment, choices: Map<String, Boolean>, defaults: FoldDefaults): Boolean =
        s.waitsOnApproval || (choices[s.id] ?: defaults.opens(s.thinkingOnly, live = s.openByDefault))

    /** A segment held open by an approval can't fold, so it doesn't count. */
    fun anyOpen(segments: List<Segment>, choices: Map<String, Boolean>, defaults: FoldDefaults): Boolean =
        segments.any { !it.waitsOnApproval && isOpen(it, choices, defaults) }

    /** The tap: anything open folds every segment, else every one opens. */
    fun toggled(segments: List<Segment>, choices: Map<String, Boolean>, defaults: FoldDefaults): Map<String, Boolean> {
        val open = !anyOpen(segments, choices, defaults)
        return choices + segments.associate { it.id to open }
    }
}

/**
 * A turn's segment folds, by group id. [instant]: the last change was the
 * fold-all button, so the rails snap — a dozen sliding together reads as a
 * jolt; a segment's own header puts its motion back.
 */
class TurnFoldState {
    val choices = mutableStateMapOf<String, Boolean>()
    var instant by mutableStateOf(false)

    fun set(id: String, open: Boolean) {
        instant = false
        choices[id] = open
    }

    /** The turn's button, under its user message; null under two blocks. */
    fun control(segments: List<TurnFold.Segment>, defaults: FoldDefaults): TurnFold.Control? {
        if (!TurnFold.shows(segments)) return null
        return TurnFold.Control(TurnFold.anyOpen(segments, choices, defaults)) {
            instant = true
            choices.putAll(TurnFold.toggled(segments, choices, defaults))
        }
    }
}

/**
 * The fold-all / open-all button: chevrons that point together to fold,
 * apart to open, and their words — the bare chevrons went unnoticed.
 */
@Composable
fun TurnFoldButton(control: TurnFold.Control, modifier: Modifier = Modifier) {
    val label = L10n.tr(if (control.anyOpen) "Collapse all" else "Expand all")
    Row(
        modifier.heightIn(min = 32.dp)
            .pressable(scale = 1f, dim = 0.6f) {
                Haptics.selection()
                control.toggle()
            }
            .semantics(mergeDescendants = true) { contentDescription = label }
            .padding(horizontal = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Sym(if (control.anyOpen) "chevron.down.chevron.up" else "chevron.up.chevron.down", IosFont.caption.semibold, Sys.secondaryLabel)
        T(label, IosFont.caption, Sys.secondaryLabel, maxLines = 1)
    }
}
