// Allow / Deny for what a chat waits on, over its composer: one place, in
// every chat, whichever tool asked. A card under the step that asked came
// only where that step was drawn. The personal chat draws none of an ACP
// agent's or a script's, a subagent's call is on no row of the chat, and so
// the list said "Awaiting approval" over a chat with nothing to press
// (postmortem/540, Discord: fan). In the personal chat also what Alma's
// background runs wait on: they work in chats of their own, whose name above
// the card opens them. Port of Chat/ComposerApprovals.swift.

package me.yetone.alma.chat

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.CubicBezierEasing
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.layout.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.*
import me.yetone.alma.networking.AsksInChat
import me.yetone.alma.networking.PendingApproval
import me.yetone.alma.support.Haptics

internal val composerAskEase = CubicBezierEasing(0.23f, 1f, 0.32f, 1f)

/** What waits over the composer of [threadId]: its own requests first, each
 *  one, then those of the chats [alsoOf] names. */
internal fun <T : AsksInChat> composerApprovals(all: List<T>, threadId: String, alsoOf: (String) -> Boolean = { false }): List<T> {
    if (all.isEmpty()) return emptyList()
    val (own, others) = all.partition { it.threadId == threadId }
    return own + others.filter { a -> a.threadId?.let(alsoOf) == true }
}

@Composable
fun ComposerApprovals(threadId: String, personal: Boolean, modifier: Modifier = Modifier) {
    val app = LocalApp.current ?: return
    val waiting = app.composerApprovals(threadId, personal)
    var last by remember { mutableStateOf<PendingApproval?>(null) }
    waiting.firstOrNull()?.let { last = it }
    AnimatedVisibility(
        waiting.isNotEmpty(),
        enter = fadeIn(tween(200, easing = composerAskEase)),
        exit = fadeOut(tween(150, easing = composerAskEase)),
    ) {
        val a = last ?: return@AnimatedVisibility
        val elsewhere = a.threadId?.takeIf { it != threadId }
        val more = waiting.size - 1
        Column(modifier, verticalArrangement = Arrangement.spacedBy(6.dp)) {
            ComposerAskHead(elsewhere, more)
            key(a.requestId) { ApprovalCard(a) }
        }
    }
}

/** Over a card that waits: the chat it is from, when that is another one (a
 *  tap opens it), and how many more wait behind it. */
@Composable
internal fun ComposerAskHead(elsewhere: String?, more: Int) {
    val app = LocalApp.current ?: return
    if (elsewhere == null && more <= 0) return
    Row(
        Modifier.pressable(enabled = elsewhere != null) {
            Haptics.selection()
            elsewhere?.let { app.open(it, push = true) }
        }.padding(horizontal = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        if (elsewhere != null) {
            val title = app.personalRuns.byThread[elsewhere]?.let { app.personalRuns.runs[it]?.title }?.takeIf { it.isNotEmpty() }
                ?: app.threads.firstOrNull { it.id == elsewhere }?.displayTitle?.takeIf { it.isNotEmpty() }
                ?: "Session"
            T(title, IosFont.footnote, Theme.Text.secondary, Modifier.weight(1f, fill = false), maxLines = 1)
        }
        if (more > 0) T("+$more", IosFont.footnote, Theme.Text.secondary, maxLines = 1)
        if (elsewhere != null) Sym("chevron.right", 8.dp, Theme.Text.secondary.copy(alpha = 0.7f))
    }
}
