package me.yetone.alma.design

import android.os.SystemClock
import androidx.compose.foundation.gestures.ScrollableState
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.pointer.PointerEvent
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.node.CompositionLocalConsumerModifierNode
import androidx.compose.ui.node.ModifierNodeElement
import androidx.compose.ui.node.PointerInputModifierNode
import androidx.compose.ui.node.currentValueOf
import androidx.compose.ui.platform.InspectorInfo
import androidx.compose.ui.platform.LocalViewConfiguration
import androidx.compose.ui.unit.IntSize
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.withTimeoutOrNull

/**
 * Whether a hand is on a list whose order changes by itself. Both homes
 * sort by what the chats are doing, and a row moved just as the thumb came
 * down on it (X: @typebymarco, postmortem/621). The order stands while a
 * finger is down or the list moves, and [BEAT_MS] longer, for the reader
 * who stopped it to aim. A tap lets go as it lifts: what it did shows at
 * once. As ListHold.swift.
 */
@Stable
class ListHand(private val now: () -> Long = SystemClock::uptimeMillis) {
    /** The list on screen. */
    var list by mutableStateOf<ScrollableState?>(null)
    private var down by mutableStateOf(false)
    /** On until [watch] has seen the scroll end, so [until] is set first. */
    private var gliding by mutableStateOf(false)
    private var stopped = false
    private var until = NEVER

    /** A finger is down, or the list moves. */
    val on: Boolean get() = down || gliding || list?.isScrollInProgress == true
    val held: Boolean get() = on || now() < until

    fun land() {
        if (down) return
        // A tap that stops the list picks nothing yet.
        stopped = gliding || list?.isScrollInProgress == true
        down = true
    }

    fun lift(tap: Boolean) {
        if (!down) return
        until = if (tap && !stopped) NEVER else now() + BEAT_MS
        down = false
    }

    /** Follows the list's scrolls, for as long as the page is there. */
    suspend fun watch() {
        snapshotFlow { list?.isScrollInProgress == true }.collect { moving ->
            if (moving) {
                gliding = true
            } else if (gliding) {
                until = now() + BEAT_MS
                gliding = false
            }
        }
    }

    /** Waits until the hand is off the list, or [wake] says not to. */
    suspend fun settled(wake: () -> Boolean = { false }) {
        while (!wake()) {
            if (on) {
                snapshotFlow { wake() || !on }.first { it }
                continue
            }
            val left = until - now()
            if (left <= 0) return
            withTimeoutOrNull(left) { snapshotFlow { wake() || on }.first { it } }
        }
    }

    companion object {
        const val BEAT_MS = 800L
        private const val NEVER = Long.MIN_VALUE / 2
    }
}

/** Tells [hand] of the fingers on this list. Watches the raw touches and
 *  takes none of them. */
fun Modifier.watchHand(hand: ListHand): Modifier = this then WatchHandElement(hand)

private data class WatchHandElement(val hand: ListHand) : ModifierNodeElement<WatchHandNode>() {
    override fun create() = WatchHandNode(hand)
    override fun update(node: WatchHandNode) {
        if (node.hand === hand) return
        node.hand.lift(tap = false)
        node.hand = hand
    }
    override fun InspectorInfo.inspectableProperties() { name = "watchHand" }
}

private class WatchHandNode(var hand: ListHand) : Modifier.Node(), PointerInputModifierNode, CompositionLocalConsumerModifierNode {
    private var from: Offset? = null
    private var moved = false

    override fun onPointerEvent(pointerEvent: PointerEvent, pass: PointerEventPass, bounds: IntSize) {
        if (pass != PointerEventPass.Initial) return
        val finger = pointerEvent.changes.firstOrNull { it.pressed }
        if (finger == null) {
            if (from != null) letGo(tap = !moved)
            return
        }
        val start = from
        if (start == null) {
            from = finger.position
            moved = false
            hand.land()
        } else if (pointerEvent.changes.size > 1 || (finger.position - start).getDistance() > currentValueOf(LocalViewConfiguration).touchSlop) {
            moved = true
        }
    }

    override fun onCancelPointerInput() = letGo(tap = false)
    override fun onDetach() = letGo(tap = false)

    private fun letGo(tap: Boolean) {
        from = null
        hand.lift(tap)
    }
}
