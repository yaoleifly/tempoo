package me.yetone.alma.threads

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import me.yetone.alma.app.AppModel
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosRow
import me.yetone.alma.design.IosSection
import me.yetone.alma.design.IosSheet
import me.yetone.alma.design.NavTextButton
import me.yetone.alma.design.NavTitle
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.support.Haptics

/** The chat being renamed and the name being typed. Set both at once
 *  (see `begin`) so the field opens already holding the current name. */
data class RenameDraft(val threadId: String? = null, val text: String = "") {
    companion object {
        fun begin(id: String, title: String): RenameDraft {
            val t = title.trim()
            return RenameDraft(id, if (t == ChatThread.UNTITLED) "" else t)
        }
    }
}

/**
 * Rename a chat: the one sheet the list (long-press a row) and the chat
 * (long-press its title) both open. A sheet, not an alert, like iOS
 * (013d7355): a medium-detent Form with one focused field, Cancel and a
 * semibold Rename that stays off while the name is empty.
 */
@Composable
fun RenameThreadSheet(app: AppModel, draft: RenameDraft, onChange: (RenameDraft) -> Unit) {
    val id = draft.threadId ?: return
    val trimmed = draft.text.trim()

    /** An empty name changes nothing. */
    fun rename() {
        if (trimmed.isEmpty()) return
        val name = trimmed
        onChange(RenameDraft())
        Haptics.selection()
        app.scope.launch { app.renameThread(id, name) }
    }

    IosSheet(onDismiss = { onChange(RenameDraft()) }, background = Theme.Surface.grouped, medium = true) {
        // Laid out like the other medium sheets (ProjectOrderView): the bar's
        // title centred 37pt under the sheet's top edge.
        Box(Modifier.fillMaxWidth().height(46.dp).padding(horizontal = 16.dp)) {
            Box(Modifier.align(Alignment.CenterStart)) { NavTextButton("Cancel") { onChange(RenameDraft()) } }
            Box(Modifier.align(Alignment.Center)) { NavTitle("Rename Chat") }
            Box(Modifier.align(Alignment.CenterEnd)) {
                NavTextButton("Rename", enabled = trimmed.isNotEmpty(), weight = FontWeight.SemiBold) { rename() }
            }
        }
        Column(Modifier.padding(top = 42.dp)) {
            IosSection {
                val focus = remember { FocusRequester() }
                LaunchedEffect(Unit) { runCatching { focus.requestFocus() } }
                IosRow(separator = false) {
                    Box(Modifier.weight(1f)) {
                        if (draft.text.isEmpty()) T("Title", IosFont.body, Sys.tertiaryLabel, maxLines = 1)
                        BasicTextField(
                            draft.text, { onChange(draft.copy(text = it)) },
                            Modifier.fillMaxWidth().focusRequester(focus),
                            singleLine = true,
                            textStyle = IosFont.body.copy(color = Theme.Text.primary),
                            cursorBrush = SolidColor(Theme.accent),
                            keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences, imeAction = ImeAction.Done),
                            keyboardActions = KeyboardActions(onDone = { rename() }),
                        )
                    }
                }
            }
        }
    }
}

@Composable
internal fun RenameSmartCategorySheet(
    category: SmartCategory?,
    text: String,
    onTextChange: (String) -> Unit,
    onDismiss: () -> Unit,
    onRename: (SmartCategory, String) -> Unit,
) {
    val cat = category ?: return
    val trimmed = text.trim()

    fun save() {
        if (trimmed.isEmpty()) return
        onDismiss()
        Haptics.selection()
        onRename(cat, trimmed)
    }

    IosSheet(onDismiss = onDismiss, background = Theme.Surface.grouped, medium = true) {
        Box(Modifier.fillMaxWidth().height(46.dp).padding(horizontal = 16.dp)) {
            Box(Modifier.align(Alignment.CenterStart)) { NavTextButton("Cancel") { onDismiss() } }
            Box(Modifier.align(Alignment.Center)) { NavTitle("Rename Category") }
            Box(Modifier.align(Alignment.CenterEnd)) {
                NavTextButton("Rename", enabled = trimmed.isNotEmpty() && trimmed != cat.name, weight = FontWeight.SemiBold) { save() }
            }
        }
        Column(Modifier.padding(top = 42.dp)) {
            IosSection {
                val focus = remember { FocusRequester() }
                LaunchedEffect(Unit) { runCatching { focus.requestFocus() } }
                IosRow(separator = false) {
                    Box(Modifier.weight(1f)) {
                        if (text.isEmpty()) T("Category name", IosFont.body, Sys.tertiaryLabel, maxLines = 1)
                        BasicTextField(
                            text, onTextChange,
                            Modifier.fillMaxWidth().focusRequester(focus),
                            singleLine = true,
                            textStyle = IosFont.body.copy(color = Theme.Text.primary),
                            cursorBrush = SolidColor(Theme.accent),
                            keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences, imeAction = ImeAction.Done),
                            keyboardActions = KeyboardActions(onDone = { save() }),
                        )
                    }
                }
            }
        }
    }
}
