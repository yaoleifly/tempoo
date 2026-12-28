// A herdr chat in a worktree of its own: in a workspace whose folder is a
// git repository, a new tab can open on a fresh branch checked out under
// ~/alma/worktrees/<repo>/<name>. The workspace remembers the choice and the
// branch it starts from; the computer's Alma keeps both and makes the
// worktree (electron/herdr/worktree.ts). The switch is in the New Tab menu;
// the base branch in the workspace's Worktree… sheet. Desktop:
// hds_worktree.go.

package me.yetone.alma.agents

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch
import me.yetone.alma.design.*
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Haptics

/** The New Tab menu's switch for [ws]: a checkmark row, as a `Toggle` in an
 *  iOS `Menu`. Only in a git repository. */
internal fun worktreeToggleItem(agents: AgentFleet?, ws: HerdrWorkspace, scope: CoroutineScope, failed: (String) -> Unit): MenuItem? {
    if (agents == null || !ws.gitRepo) return null
    val on = ws.worktree.on
    return MenuItem("Worktree", "arrow.triangle.branch", checked = on) {
        Haptics.selection()
        scope.launch {
            try {
                agents.setWorktree(ws, on = !on)
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                Haptics.notify(Haptics.Notify.Error)
                failed(ErrorText.of(e, e.toString()))
            }
        }
    }
}

/** Worktree…: the workspace's choice and base branch; on a computer
 *  answering, in a git repository. */
internal fun worktreeItem(agents: AgentFleet?, ws: HerdrWorkspace, open: (HerdrWorkspace) -> Unit): MenuItem? {
    if (!ws.gitRepo) return null
    val m = agents?.member(ws.id)?.model ?: return null
    if (!m.connected || !m.herdrOnline) return null
    return MenuItem("Worktree…", "arrow.triangle.branch") { open(ws) }
}

/** The Worktree sheet of a herdr workspace, titled with its name. [save]
 *  sends the choice and the base branch ("": the computer picks one). */
@Composable
internal fun WorktreeSheet(
    name: String,
    initial: WorktreeSetting,
    onDismiss: () -> Unit,
    save: suspend (on: Boolean, base: String) -> Unit,
) {
    val scope = rememberCoroutineScope()
    var on by remember { mutableStateOf(initial.on) }
    var base by remember { mutableStateOf(initial.base) }
    var saving by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val changed = on != initial.on || base.trim() != initial.base

    fun submit() {
        if (saving) return
        saving = true
        error = null
        scope.launch {
            try {
                save(on, base.trim())
                Haptics.notify(Haptics.Notify.Success)
                onDismiss()
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                Haptics.notify(Haptics.Notify.Error)
                error = ErrorText.of(e, e.toString())
            } finally {
                saving = false
            }
        }
    }

    IosSheet({ if (!saving) onDismiss() }, background = Theme.Surface.grouped, medium = true) {
        NavBar(
            title = { NavTitle(name) },
            leading = { NavTextButton("Cancel", enabled = !saving) { onDismiss() } },
            trailing = {
                if (saving) Box(Modifier.size(44.dp), contentAlignment = Alignment.Center) { Spinner() }
                else NavTextButton("Save", enabled = changed, weight = FontWeight.SemiBold) { submit() }
            },
        )
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(top = 8.dp).iosBottomSafeArea().imePadding()) {
            IosSection {
                IosRow {
                    T("New chats get their own worktree", IosFont.body, Theme.Text.primary, Modifier.weight(1f))
                    Spacer(Modifier.width(8.dp))
                    IosToggle(on, { on = it; error = null }, enabled = !saving)
                }
                IosRow(separator = false) {
                    T("Base branch", IosFont.body, Theme.Text.primary)
                    Spacer(Modifier.width(12.dp))
                    val mono = IosFont.body.monospaced
                    BasicTextField(
                        base, { base = it; error = null }, Modifier.weight(1f),
                        enabled = !saving,
                        textStyle = mono.copy(color = Theme.Text.primary, textAlign = androidx.compose.ui.text.style.TextAlign.End),
                        singleLine = true,
                        cursorBrush = SolidColor(Theme.accent),
                        keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.None, autoCorrectEnabled = false, imeAction = ImeAction.Done),
                        keyboardActions = KeyboardActions(onDone = { if (changed) submit() }),
                        decorationBox = { inner ->
                            Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.CenterEnd) {
                                if (base.isEmpty()) T("Automatic", mono, Sys.tertiaryLabel, maxLines = 1)
                                inner()
                            }
                        },
                    )
                }
            }
            error?.let { e ->
                IosSection {
                    IosRow(separator = false) { T(e, IosFont.body, Theme.Text.destructive) }
                }
            }
        }
    }
}
