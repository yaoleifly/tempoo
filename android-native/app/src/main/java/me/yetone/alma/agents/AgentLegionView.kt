// The legion on the phone (Discord: jym): the operations in progress and the
// squads, reached from the agents list like the boards. An operation opens
// its commander's chat with the battle sheet; a squad starts a new operation
// from a task typed here. Building squads stays on the computer. iOS:
// Legion/LegionHomeView.swift.

package me.yetone.alma.agents

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.*
import me.yetone.alma.design.rememberSheetState
import me.yetone.alma.legion.Legion
import me.yetone.alma.legion.LegionDraft
import me.yetone.alma.legion.LegionL
import me.yetone.alma.legion.LegionOpenRequest
import me.yetone.alma.networking.LegionApi
import me.yetone.alma.networking.LegionSquadRow
import me.yetone.alma.networking.LegionView
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Haptics

@Composable
fun LegionHomeView() {
    val app = LocalApp.current ?: return
    val scope = rememberCoroutineScope()
    var ops by remember { mutableStateOf<List<LegionView>>(emptyList()) }
    var squads by remember { mutableStateOf<List<LegionSquadRow>>(emptyList()) }
    var loaded by remember { mutableStateOf(false) }
    var loadError by remember { mutableStateOf<String?>(null) }
    var deploying by remember { mutableStateOf<LegionSquadRow?>(null) }
    var failure by remember { mutableStateOf<String?>(null) }

    suspend fun load() {
        val b = app.backend(null) ?: return
        val api = LegionApi(b)
        try {
            ops = api.active()
            squads = api.squads().orEmpty()
            loadError = null
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            loadError = ErrorText.of(e, e.toString())
        }
        loaded = true
    }
    LaunchedEffect(app.connectionGeneration, app.legionTick) { load() }

    fun open(lead: String?, op: String?) {
        val o = Legion.openOf(lead) ?: return
        Haptics.selection()
        if (op != null) app.legionOpen = LegionOpenRequest(op, null)
        if (!me.yetone.alma.lead.leadOpen(app, o, null)) failure = LegionL.failed
    }

    AgentListPage(
        title = LegionL.title,
        onRefresh = { scope.launch { load() } },
        overlay = {
            if (!loaded) Spinner()
            else if (ops.isEmpty() && squads.isEmpty()) {
                val e = loadError
                if (e != null) ContentUnavailable(LegionL.loadFailed, "exclamationmark.triangle", e)
                else ContentUnavailable(LegionL.empty, "person.2", LegionL.emptyHint)
            }
        },
    ) {
        item("top") { Spacer(Modifier.height(18.dp)) }
        if (ops.isNotEmpty()) {
            item("ops") {
                IosSection(header = LegionL.inOperation, modifier = Modifier.animateItem().padding(bottom = 18.dp)) {
                    ops.forEachIndexed { i, v ->
                        IosRow(onClick = { open(v.op.lead, v.op.id) }, separator = i < ops.lastIndex) { OpLines(v) }
                    }
                }
            }
        }
        if (squads.isNotEmpty()) {
            item("squads") {
                IosSection(header = LegionL.squads, modifier = Modifier.animateItem().padding(bottom = 18.dp)) {
                    squads.forEachIndexed { i, s ->
                        IosRow(
                            onClick = { if (s.activeLead != null) open(s.activeLead, s.activeOp) else deploying = s },
                            separator = i < squads.lastIndex,
                        ) { SquadLines(s) }
                    }
                }
            }
        }
    }

    deploying?.let { s ->
        LegionDeploySheet({ app.backend(null)?.let(::LegionApi) }, s, onDismiss = { deploying = null }) { lead, op -> deploying = null; open(lead, op) }
    }
    failure?.let { f ->
        IosAlert(f, null, listOf(AlertButton("OK", AlertButton.Role.Cancel)), onDismiss = { failure = null })
    }
}

@Composable
private fun RowScope.OpLines(v: LegionView) {
    // A member waiting, or one with an open question (the commander's too), each once.
    val needsYou = (v.op.members.filter { it.state == "needs_you" }.map { it.callsign } + v.op.openAsks.map { it.from }).toSet().size
    val working = v.op.members.count { it.state == "working" || it.state == "starting" }
    val status = when {
        v.op.paused -> LegionL.paused
        v.op.briefing -> LegionL.briefing
        needsYou > 0 -> LegionL.needsYou(needsYou)
        else -> LegionL.working(working)
    }
    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(v.squad.name.ifEmpty { LegionL.squads }, Modifier.weight(1f), color = Theme.Text.primary, style = IosFont.body, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Spacer(Modifier.width(8.dp))
            T(status, IosFont.footnote.copy(fontWeight = if (needsYou > 0) FontWeight.SemiBold else FontWeight.Normal), if (needsYou > 0) Theme.accent else Sys.secondaryLabel, maxLines = 1)
        }
        if (v.op.task.isNotBlank()) {
            Text(v.op.task, color = Sys.secondaryLabel, style = IosFont.subheadline, maxLines = 2, overflow = TextOverflow.Ellipsis)
        }
    }
}

@Composable
private fun RowScope.SquadLines(s: LegionSquadRow) {
    ListLinkTile("person.2")
    Spacer(Modifier.width(12.dp))
    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Text(s.name, color = Theme.Text.primary, style = IosFont.body, maxLines = 1, overflow = TextOverflow.Ellipsis)
        val sub = listOf(s.folder, LegionL.members(s.members)).filter { it.isNotEmpty() }.joinToString(" · ")
        Text(sub, color = Sys.secondaryLabel, style = IosFont.footnote, maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
    if (s.activeOp != null) {
        Spacer(Modifier.width(8.dp))
        T(LegionL.inOperation, IosFont.footnote, Sys.secondaryLabel, maxLines = 1)
    }
}

/** A new operation for a squad: the task, then go. */
@Composable
internal fun LegionDeploySheet(api: () -> LegionApi?, squad: LegionSquadRow, onDismiss: () -> Unit, started: (String, String?) -> Unit) {
    val scope = rememberCoroutineScope()
    var task by remember(squad.id) { mutableStateOf(LegionDraft.text(squad.id).let { TextFieldValue(it, TextRange(it.length)) }) }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val focus = remember { FocusRequester() }
    LaunchedEffect(Unit) { runCatching { focus.requestFocus() } }

    fun go() {
        val text = task.text.trim()
        val api = api() ?: return
        if (text.isEmpty() || busy) return
        busy = true
        error = null
        scope.launch {
            try {
                val (lead, op) = api.deploy(squad.id, text)
                LegionDraft.keep("", squad.id)
                Haptics.notify(Haptics.Notify.Success)
                if (lead.isNotEmpty()) started(lead, op) else onDismiss()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                Haptics.notify(Haptics.Notify.Error)
                error = ErrorText.of(e, e.toString())
            } finally {
                busy = false
            }
        }
    }

    IosSheet({ if (!busy) onDismiss() }, rememberSheetState(skipPartiallyExpanded = false), twoDetents = true, background = Theme.Surface.grouped) {
        NavBar(
            title = { NavTitle(squad.name) },
            leading = { NavTextButton("Cancel", enabled = !busy) { onDismiss() } },
            trailing = {
                if (busy) Box(Modifier.size(44.dp), contentAlignment = Alignment.Center) { Spinner() }
                else NavTextButton(LegionL.go, enabled = task.text.isNotBlank(), weight = FontWeight.SemiBold) { go() }
            },
        )
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(top = 8.dp).iosBottomSafeArea().imePadding()) {
            IosSection(footer = error) {
                IosRow(separator = false) {
                    val style = IosFont.body.copy(color = Theme.Text.primary)
                    BasicTextField(
                        task, { task = it; LegionDraft.keep(it.text, squad.id) },
                        Modifier.weight(1f).focusRequester(focus).testTag("legionDeployTask"),
                        textStyle = style,
                        minLines = 8,
                        maxLines = 14,
                        cursorBrush = SolidColor(Theme.accent),
                        keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences),
                        decorationBox = { inner ->
                            Box {
                                if (task.text.isEmpty()) T(LegionL.taskPrompt, style, Sys.tertiaryLabel)
                                inner()
                            }
                        },
                    )
                }
            }
        }
    }
}
