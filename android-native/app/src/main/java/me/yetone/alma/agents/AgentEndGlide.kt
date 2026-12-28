package me.yetone.alma.agents

import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import kotlin.math.abs
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.launch
import me.yetone.alma.design.PageWay

/**
 * The page's way to its end when a row comes or goes there. The end was
 * pinned in the frame the row came in, so the whole chat stood somewhere else
 * at once: a message sent moved everything up by its height in one frame.
 *
 * The row is laid out where it will be on the page, below the reading area,
 * and the page comes up to it; a row that goes leaves its room, which closes.
 * One spring for both ([PageWay]), going on from where it is when more comes meanwhile
 * (the composer grows, another row, words streaming in), so the page never
 * starts over. (iOS: glideStep in Chat/ChatCollectionView.swift.)
 */
@Stable
internal class AgentEndGlide {
    /** On its way: nothing else puts the page at its end meanwhile. */
    var on by mutableStateOf(false); private set

    /** Room under the last row still to close, in px: kept in the list's
     *  bottom padding while the page comes down. */
    var room by mutableFloatStateOf(0f); private set

    /** How far the end is below the reading area, as the list last laid out;
     *  Float.MAX_VALUE with the last row off the page. */
    internal var gap: () -> Float = { 0f }

    /** A row that went is not where it goes to yet, the field over the
     *  composer: its room closes as the composer grows for it. A few frames
     *  sooner and the page came down only to be pushed up again. */
    internal var waits: () -> Boolean = { false }

    /** What [settled] saw last. */
    private var seen: List<AgentRow> = emptyList()
    private var since = 0L

    /** On its way up. */
    val rising: Boolean get() = on && room <= 0f

    /** How far the rows still move: up (above 0) or down. For what is drawn
     *  over the page and lands on one of them. */
    fun toCome(): Float = when {
        !on -> 0f
        room > 0f -> -room
        else -> gap().let { if (it == Float.MAX_VALUE) 0f else maxOf(0f, it) }
    }

    /**
     * The rows are [rows] now, not laid out yet. Whether the end is to be
     * pinned in this frame; else the page glides there, or already does.
     */
    fun settled(rows: List<AgentRow>, list: LazyListState, still: Boolean, scope: CoroutineScope, following: () -> Boolean, now: Long = System.nanoTime()): Boolean {
        val before = seen
        seen = rows
        if (since == 0L && rows.isNotEmpty()) since = now
        if (rows.isEmpty()) return false
        if (!following()) return false
        when (val change = change(before, rows)) {
            Change.None -> return !on
            Change.Other -> return true
            is Change.Came -> {
                if (on) return false
                if (still || now - since < SETTLED_NANOS || !shows(list, change.after)) return true
                start(list, scope, following)
                return false
            }
            is Change.Went -> {
                val info = list.layoutInfo
                val kept = info.visibleItemsInfo.firstOrNull { it.key == change.after }
                val last = info.visibleItemsInfo.lastOrNull()?.takeIf { it.index == info.totalItemsCount - 1 }
                // With the page at its top already nothing moves.
                if (still || now - since < SETTLED_NANOS || kept == null || last == null || !list.canScrollBackward) return !on
                val went = (last.offset + last.size - kept.offset - kept.size) - (maxOf(0f, gap()) - room)
                // Less than what the page still had to come up: that much less to go.
                if (on && went <= 0f) return false
                room = maxOf(0f, went)
                if (!on) start(list, scope, following)
                return true
            }
        }
    }

    /** To the end from wherever the page is read: a message sent is one its
     *  sender wants to see land. */
    fun toEnd(list: LazyListState, scope: CoroutineScope, following: () -> Boolean) {
        if (!on) start(list, scope, following)
    }

    private fun shows(list: LazyListState, key: String): Boolean =
        !list.isScrollInProgress && list.layoutInfo.visibleItemsInfo.any { it.key == key }

    private fun start(list: LazyListState, scope: CoroutineScope, following: () -> Boolean) {
        on = true
        scope.launch(start = CoroutineStart.UNDISPATCHED) { run(list, following) }
    }

    private suspend fun run(list: LazyListState, following: () -> Boolean) {
        fun pin() = list.requestScrollToItem(maxOf(0, list.layoutInfo.totalItemsCount - 1), Int.MAX_VALUE / 2)
        var x = 0f
        var v = 0f
        var last = 0L
        var jumped = false
        var waited = 0
        try {
            while (true) {
                // The first frame of a row that came lays it out; the page
                // moves from the next one on.
                val go = withFrameNanos { now ->
                    if (last == 0L && room > 0f && waited < WAIT && waits()) { waited += 1; return@withFrameNanos Next.Frame }
                    val dt = if (last == 0L) PageWay.FIRST else (now - last) / 1e9f
                    last = now
                    if (room <= 0f && (!following() || list.isScrollInProgress)) return@withFrameNanos Next.Done
                    val area = list.layoutInfo.viewportSize.height
                    val g = maxOf(0f, gap())
                    if (g > area * FAR) return@withFrameNanos if (!jumped) Next.Jump else { pin(); Next.Done }
                    val m = g - room
                    // What came meanwhile is taken in, the speed kept.
                    if (abs(m - x) >= 1f) x = m
                    val (to, speed) = step(x, v, dt)
                    if (to >= 0f) {
                        room = 0f
                        if (m > to) list.dispatchRawDelta(m - to)
                    } else {
                        room = -to
                        if (g > 0f && following() && !list.isScrollInProgress) pin()
                    }
                    x = to
                    v = speed
                    if (to == 0f) Next.Done else Next.Frame
                }
                when (go) {
                    Next.Done -> return
                    Next.Frame -> {}
                    Next.Jump -> {
                        // Read higher up, or a page of text came: there at
                        // once, but for the last of the way.
                        jumped = true
                        list.scrollToItem(maxOf(0, list.layoutInfo.totalItemsCount - 1), Int.MAX_VALUE / 2)
                        val info = list.layoutInfo
                        list.dispatchRawDelta(-minOf(info.viewportSize.height * 0.4f, info.afterContentPadding * 0.9f))
                    }
                }
            }
        } finally {
            room = 0f
            on = false
        }
    }

    private enum class Next { Frame, Jump, Done }

    /** What became of the rows at the end. */
    internal sealed interface Change {
        /** The last row is the same one. */
        data object None : Change
        /** Rows came under [after], the last one before. */
        data class Came(val after: String) : Change
        /** The rows under [after] went, which is the last one now. */
        data class Went(val after: String) : Change
        /** Another chat, or one read again. */
        data object Other : Change
    }

    internal companion object {
        /** Rows still come in by the page after a chat opens: they are there,
         *  not on their way. */
        const val SETTLED_NANOS = 600_000_000L
        /** Further than this share of the page it would be a run, not a glide. */
        const val FAR = 0.5f
        /** Frames, for words that never get to the field. */
        const val WAIT = 5

        fun change(before: List<AgentRow>, now: List<AgentRow>): Change {
            val last = before.lastOrNull()?.key ?: return Change.Other
            if (now.isEmpty()) return Change.Other
            if (now.last().key == last) return Change.None
            if (now.any { it.key == last }) return Change.Came(last)
            val end = now.last().key
            return if (before.any { it.key == end }) Change.Went(end) else Change.Other
        }

        /** [dt] seconds on: where it is and how fast it goes, on a spring that
         *  doesn't pass 0 (unless it came in with the speed to). */
        fun step(x: Float, v: Float, dt: Float): Pair<Float, Float> {
            val (to, speed) = PageWay.step(x, v, dt)
            return if (abs(to) < 0.5f && abs(speed) < 8f) 0f to 0f else to to speed
        }
    }
}
