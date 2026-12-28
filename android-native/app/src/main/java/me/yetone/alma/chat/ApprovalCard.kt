// A tool call waiting on the user's OK (a Bash command, say), answered from
// the phone: Deny, Allow in Chat, Allow. Shown over the chat's composer
// (ComposerApprovals.kt), on a subagent's page under the step that asked,
// while the server still holds the request; afterwards the step's own row
// says what happened. Port of Chat/ApprovalCard.swift.

package me.yetone.alma.chat

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.*
import me.yetone.alma.networking.PendingApproval
import me.yetone.alma.support.Haptics

@Composable
fun ApprovalCards(parts: List<Part>) {
    val app = LocalApp.current ?: return
    val ids = parts.mapNotNull { it.toolCallId }
    val a = app.pendingApproval(ids) ?: return
    ApprovalCard(a)
}

@Composable
fun ApprovalCard(request: PendingApproval) {
    val app = LocalApp.current ?: return
    val scope = rememberCoroutineScope()
    val reduceMotion = LocalReduceMotion.current || plainEffects
    var sending by remember(request.requestId) { mutableStateOf(false) }
    var chosenAction by remember(request.requestId) { mutableStateOf<String?>(null) }
    fun answer(action: String, filled: Boolean) {
        if (sending) return
        sending = true
        chosenAction = action
        Haptics.impact(if (filled) Haptics.Impact.Rigid else Haptics.Impact.Light)
        scope.launch {
            try {
                Hitstop.commit(reduceMotion)
                app.answerApproval(request, action)
            } finally {
                sending = false
                chosenAction = null
            }
        }
    }
    val shape = RoundedCornerShape(16.dp)
    Column(
        Modifier.fillMaxWidth().clip(shape).background(Theme.Surface.code)
            .border(1.dp, if (chosenAction != null) Theme.Text.primary.copy(alpha = 0.28f) else Theme.Status.waiting.copy(alpha = 0.35f), shape)
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
            Sym("hand.raised.fill", IosFont.subheadline, if (request.danger) Theme.Text.destructive else Theme.Status.waiting)
            // The server words it in English; a known title reads in the app's language.
            T(request.title.ifEmpty { "Allow Bash Command?" }, IosFont.subheadline.semibold)
        }
        val asked = request.asked
        asked?.let { c ->
            T(
                c, IosFont.footnote.copy(fontFamily = FontFamily.Monospace), Theme.Text.primary,
                Modifier.fillMaxWidth().clip(RoundedCornerShape(10.dp))
                    .background(Theme.Text.primary.copy(alpha = 0.05f)).padding(10.dp),
                maxLines = 6,
            )
        }
        request.description?.takeIf { it.isNotEmpty() }?.let { T(it, IosFont.footnote, Sys.secondaryLabel) }
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            ApprovalButton("Deny", filled = false, picked = chosenAction == "deny", reduceMotion = reduceMotion, enabled = !sending) { answer("deny", false) }
            ApprovalButton("Allow in Chat", filled = false, picked = chosenAction == "allow_always", reduceMotion = reduceMotion, enabled = !sending) { answer("allow_always", false) }
            ApprovalButton("Allow", filled = true, picked = chosenAction == "allow_once", reduceMotion = reduceMotion, enabled = !sending) { answer("allow_once", true) }
        }
        T(
            "Run every tool without asking from now on", IosFont.footnote, Sys.secondaryLabel,
            Modifier.fillMaxWidth().pressable(enabled = !sending) {
                sending = true
                chosenAction = "allow_all"
                Haptics.impact(Haptics.Impact.Rigid)
                scope.launch {
                    try {
                        Hitstop.commit(reduceMotion)
                        app.approveAllTools(request)
                    } finally {
                        sending = false
                        chosenAction = null
                    }
                }
            },
            align = TextAlign.End,
        )
    }
}

@Composable
private fun RowScope.ApprovalButton(title: String, filled: Boolean, picked: Boolean, reduceMotion: Boolean, enabled: Boolean, onClick: () -> Unit) {
    val scale = if (picked && !reduceMotion) 0.96f else 1f
    Box(
        Modifier.weight(1f).height(38.dp)
            .graphicsLayer { scaleX = scale; scaleY = scale }
            .clip(CircleShape)
            .background(if (filled) Theme.Text.primary else Theme.Text.primary.copy(alpha = if (picked) 0.18f else 0.08f))
            .pressable(enabled = enabled, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        T(title, IosFont.subheadline.semibold, if (filled) Theme.Surface.background else Theme.Text.primary, maxLines = 1)
    }
}
