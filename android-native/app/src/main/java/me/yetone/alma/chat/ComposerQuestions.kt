// The question a chat waits on, over its composer: one place, in every chat,
// whichever tool asked. The card was hung on the step that asked, so it came
// only where that step is drawn: a bot's chat and a bot room draw no steps,
// and an ACP agent's question has none of the names we know. The computer
// waited, the list said so, and the chat had nothing to answer with
// (postmortem/782). Drawn from `app.pendingQuestions`, the same list the
// "waiting for you" marks are read from. Port of Chat/ComposerQuestions.swift.

package me.yetone.alma.chat

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.layout.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.*
import me.yetone.alma.networking.PendingQuestion

/** The turn's own capsule floats over the composer, clear of the header. */
internal val QUESTION_CLEAR = 48.dp

/** In the composer's column, given what the rest of it leaves (`weight`, not
 *  filled): the card is measured after the composer and scrolls inside.
 *  [header] is where the page's header ends. */
@Composable
fun ComposerQuestions(threadId: String, personal: Boolean, header: Dp, modifier: Modifier = Modifier) {
    val app = LocalApp.current ?: return
    val waiting = app.composerQuestions(threadId, personal)
    var last by remember { mutableStateOf<PendingQuestion?>(null) }
    waiting.firstOrNull()?.let { last = it }
    AnimatedVisibility(
        waiting.isNotEmpty(),
        modifier,
        enter = fadeIn(tween(200, easing = composerAskEase)),
        exit = fadeOut(tween(150, easing = composerAskEase)),
    ) {
        val q = last ?: return@AnimatedVisibility
        Column(
            Modifier.padding(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, bottom = 8.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            ComposerAskHead(q.threadId?.takeIf { it != threadId }, waiting.size - 1)
            key(q.requestId) { PendingQuestionCard(q, ceiling = header + QUESTION_CLEAR) }
        }
    }
}
