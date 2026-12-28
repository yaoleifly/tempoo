package me.yetone.alma.threads

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.agents.UndoNote
import me.yetone.alma.agents.UndoToast
import me.yetone.alma.agents.floatUpEnter
import me.yetone.alma.agents.floatUpExit
import me.yetone.alma.app.AppModel
import me.yetone.alma.support.Haptics

/**
 * Chats just deleted in a list: off it at once, deleted on the computer only
 * when Undo is no longer on offer (iOS ThreadsView `delete`). A swipe alone
 * deletes a chat, so a slip has to cost one tap, not a visit to Recently
 * Deleted.
 *
 * The app's, not a page's: the list, Archived and Background Sessions show
 * the same note, and leaving them neither loses the delete nor brings the
 * chat back.
 */
@Stable
class UndoDelete(private val scope: CoroutineScope, private val erase: suspend (Set<String>) -> Unit) {
    /** What the lists leave out: the chats of the note, and those on their way to the computer. */
    var gone by mutableStateOf<Set<String>>(emptySet()); private set
    var note by mutableStateOf<UndoNote?>(null); private set
    private var waiting: Set<String> = emptySet()
    private var timer: Job? = null

    /** A second delete ends the first one's Undo. */
    fun delete(ids: Set<String>) {
        if (ids.isEmpty()) return
        settle()
        waiting = ids
        gone = gone + ids
        lateinit var own: UndoNote
        own = UndoNote(if (ids.size == 1) "Chat deleted" else "${ids.size} chats deleted") {
            // Pressed as it left, for another one or for good: too late.
            if (note === own) {
                timer?.cancel()
                waiting = emptySet()
                gone = gone - ids
                note = null
            }
        }
        note = own
        timer = scope.launch {
            delay(KEEPS)
            settle()
        }
    }

    /** The chats of the note, if any, are deleted now. */
    fun settle() {
        timer?.cancel()
        timer = null
        note = null
        val ids = waiting
        waiting = emptySet()
        if (ids.isEmpty()) return
        // Its own coroutine: cancelling the timer must not stop the delete.
        // Under way before this returns: a switch to another computer settles
        // first, and what was deleted is the old one's.
        scope.launch(start = CoroutineStart.UNDISPATCHED) {
            erase(ids)
            gone = gone - ids
        }
    }

    companion object { const val KEEPS = 4_000L }
}

/** "Chat deleted · Undo", over the foot of a list of chats. */
@Composable
internal fun UndoDeleteToast(app: AppModel, modifier: Modifier = Modifier) {
    val note = app.undoDelete.note
    // Its words stay while it leaves.
    var shown by remember { mutableStateOf<UndoNote?>(null) }
    note?.let { shown = it }
    AnimatedVisibility(note != null, modifier, enter = floatUpEnter(), exit = floatUpExit()) {
        shown?.let { n ->
            key(n.id) {
                UndoToast(n.text, Modifier.padding(horizontal = 16.dp).padding(bottom = 8.dp), undo = n.undo?.let { undo ->
                    {
                        Haptics.selection()
                        undo()
                    }
                })
            }
        }
    }
}
