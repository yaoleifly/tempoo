package me.yetone.alma.chat

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch
import me.yetone.alma.app.AppModel
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.MenuItem
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.SpinnerSize
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.pressable
import me.yetone.alma.design.semibold
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.ApiError
import me.yetone.alma.support.JsonValue

// A routine writes each run in a conversation of its own and posts the result
// in the one it belongs to. What is asked and answered in the run after that
// stays there; a reply's menu sends one of those on, cards and all, when the
// person wants it over there too. Port of Chat/RoutinePostBack.swift.

sealed class PostBackNotice {
    data object Sending : PostBackNotice()
    data class Sent(val threadId: String, val name: String?) : PostBackNotice()
    data class Failed(val message: String) : PostBackNotice()
}

/** Sends a reply written in a routine's run to the conversation the routine
 *  belongs to, and says which one that was. */
suspend fun AlmaApi.postBack(messageId: String): String {
    val r = backend.post("/api/cron/post-back", JsonValue.of("messageId" to messageId))
    if (r.isOK) r.json?.get("threadId")?.string?.let { return it }
    throw ApiError(r.status, when {
        // A computer that doesn't know the route says no more than 404.
        r.status == 404 && r.json?.get("error")?.string != null -> "The conversation was deleted"
        r.status == 404 -> "Update Alma on your computer to do this from here."
        r.status == 409 -> "The conversation is busy, try again in a moment"
        else -> "Couldn't send the reply"
    })
}

/** What a conversation is called in this menu: its bot's name or its title,
 *  cut short. Null when it is not among the chats the phone has. */
fun AppModel.postBackName(id: String): String? {
    val name = bots.dmBot(id)?.name ?: threads.firstOrNull { it.id == id }?.displayTitle
    if (name.isNullOrEmpty()) return null
    return if (name.length > 40) name.take(39) + "…" else name
}

/** Send to "…" in the menu of a reply in a routine's run; null in any other
 *  conversation. */
fun postBackMenuItem(thread: ThreadModel, message: ChatMessage, scope: CoroutineScope): MenuItem? {
    if (thread.postBackTarget == null || message.isOptimistic) return null
    val name = thread.postBackName
    return MenuItem(
        if (name != null) "Send to “$name”" else "Send to its conversation",
        "paperplane",
        enabled = thread.postBackNotice != PostBackNotice.Sending,
    ) { scope.launch { thread.postBack(message.id) } }
}

/** How it went, above the composer. */
@Composable
fun PostBackStrip(state: PostBackNotice, open: (String) -> Unit) {
    val text = when (state) {
        PostBackNotice.Sending -> "Sending…"
        is PostBackNotice.Sent -> if (state.name != null) "Sent to “${state.name}”" else "Sent to its conversation"
        is PostBackNotice.Failed -> state.message
    }
    Row(
        Modifier.padding(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, top = 6.dp)
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(Theme.Surface.code),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Row(
            Modifier.weight(1f).padding(horizontal = 12.dp, vertical = 8.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            when (state) {
                PostBackNotice.Sending -> Spinner(SpinnerSize.small)
                is PostBackNotice.Sent -> Sym("checkmark", IosFont.caption.semibold, Theme.accent)
                is PostBackNotice.Failed -> Sym("exclamationmark.triangle", IosFont.caption.semibold, Theme.Text.destructive)
            }
            T(text, IosFont.caption, Theme.Text.secondary, Modifier.weight(1f), maxLines = 2)
        }
        if (state is PostBackNotice.Sent) {
            T("Open", IosFont.caption.semibold, Theme.accent,
                Modifier.pressable { open(state.threadId) }.padding(horizontal = 12.dp, vertical = 8.dp), maxLines = 1)
        }
    }
}
