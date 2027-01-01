// AskUserQuestion, phone edition. While the Mac is blocked the live card is
// over the composer (ComposerQuestions): tap options, type something else,
// Submit or Skip. In the conversation the step says it waits, and afterwards
// what was chosen, read from the tool part, so history reads the same after
// a reload as it did in the moment.
// Port of Chat/QuestionCard.swift.

package me.yetone.alma.chat

import androidx.compose.animation.animateColorAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.layout.layoutId
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.launch
import me.yetone.alma.agents.PromptCardLayout
import me.yetone.alma.agents.PromptCardScrolls
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.*
import me.yetone.alma.networking.PendingQuestion
import me.yetone.alma.networking.QuestionAnswer
import me.yetone.alma.networking.UserQuestion
import me.yetone.alma.support.Haptics

@Composable
fun QuestionCard(part: Part) {
    val app = LocalApp.current ?: return
    val hint = part.threadIdHint
    val mine = if (!hint.isNullOrEmpty()) app.pendingQuestions(hint) else app.pendingQuestions
    val pending: PendingQuestion? = run {
        mine.firstOrNull { it.toolCallId != null && it.toolCallId == part.toolCallId }?.let { return@run it }
        if (part.state == "output-available" || part.state == "output-error") return@run null
        val firstText = part.input["questions"]?.get(0)?.get("question")?.string
        mine.firstOrNull { it.questions.firstOrNull()?.question == firstText }
    }
    // No composer on the page (a subagent's): the live card stands at the step.
    if (pending != null && LocalThread.current == null) PendingQuestionCard(pending) else AnsweredQuestionCard(part)
}

// MARK: - Live

/** [ceiling]: how far short of the page's top it ends; past that the
 *  questions scroll, Skip and Submit staying in reach. Null in a page that
 *  scrolls itself: as tall as it is. */
@Composable
fun PendingQuestionCard(request: PendingQuestion, ceiling: Dp? = null) {
    val app = LocalApp.current ?: return
    val scope = rememberCoroutineScope()
    // What was picked and written so far, when the chat was left halfway.
    var answers by remember(request.requestId) { mutableStateOf(app.questionDraft(request)) }
    var sending by remember(request.requestId) { mutableStateOf(false) }
    val complete = answers.isNotEmpty() && answers.all { it.isAnswered }

    val reduceMotion = LocalReduceMotion.current || plainEffects
    fun submit(a: List<QuestionAnswer>?) {
        if (sending) return
        sending = true
        Haptics.impact(if (a == null) Haptics.Impact.Light else Haptics.Impact.Rigid)
        scope.launch {
            try {
                Hitstop.commit(reduceMotion)
                app.answerQuestion(request, a)
            } finally {
                sending = false
            }
        }
    }

    val shape = RoundedCornerShape(16.dp)
    PromptCardLayout(
        spacing = 0.dp,
        ceiling = ceiling ?: 0.dp,
        Modifier.fillMaxWidth().clip(shape).background(Theme.Surface.code)
            .border(1.dp, Theme.accent.copy(alpha = 0.35f), shape),
    ) {
        Column(
            Modifier.layoutId(PromptCardScrolls.Choices).fillMaxWidth()
                .then(if (ceiling != null) Modifier.verticalScroll(rememberScrollState()) else Modifier),
        ) {
            request.questions.forEachIndexed { index, q ->
                QuestionBlock(
                    question = q,
                    answer = answers.getOrNull(index) ?: QuestionAnswer(),
                    onAnswer = { v ->
                        if (index in answers.indices) {
                            answers = answers.toMutableList().also { it[index] = v }
                            app.keepQuestionDraft(answers, request.requestId)
                        }
                    },
                    counter = if (request.questions.size > 1) "${q.id + 1}/${request.questions.size}" else null,
                )
                if (q.id != request.questions.lastOrNull()?.id) Hairline(Modifier.padding(horizontal = 14.dp))
            }
        }
        Row(
            Modifier.fillMaxWidth().padding(start = 14.dp, end = 14.dp, top = 10.dp, bottom = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(Modifier.height(34.dp).pressable(enabled = !sending) { submit(null) }, contentAlignment = Alignment.Center) {
                T("Skip", IosFont.subheadline.medium, Sys.secondaryLabel)
            }
            Spacer(Modifier.weight(1f))
            val bg by animateColorAsState(
                if (complete) Theme.accent else Theme.Palette.mutedForeground.copy(alpha = 0.35f), Motion.snappy(), label = "submit",
            )
            Row(
                Modifier.height(34.dp).clip(CircleShape).background(bg)
                    .pressable(enabled = complete && !sending) { submit(answers) }
                    .padding(horizontal = 16.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (sending) Spinner(SpinnerSize.mini, Color.White)
                T("Submit", IosFont.subheadline.semibold, Color.White)
            }
        }
    }
}

@Composable
private fun QuestionBlock(question: UserQuestion, answer: QuestionAnswer, onAnswer: (QuestionAnswer) -> Unit, counter: String?) {
    var customFocused by remember { mutableStateOf(false) }
    val focusManager = LocalFocusManager.current
    val focusRequester = remember { FocusRequester() }

    fun toggle(label: String) {
        Haptics.selection()
        if (question.multiSelect) {
            val sel = answer.selected.toMutableList()
            if (!sel.remove(label)) sel.add(label)
            onAnswer(answer.copy(selected = sel))
        } else {
            val sel = if (answer.selected == listOf(label)) emptyList() else listOf(label)
            if (sel.isNotEmpty()) {
                onAnswer(answer.copy(selected = sel, custom = ""))
                focusManager.clearFocus()
            } else {
                onAnswer(answer.copy(selected = sel))
            }
        }
    }

    Column(
        Modifier.fillMaxWidth().padding(start = 14.dp, end = 14.dp, top = 12.dp, bottom = 10.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            if (question.header.isNotEmpty()) HeaderChip(question.header)
            Spacer(Modifier.weight(1f))
            if (counter != null) T(counter, IosFont.caption2.copy(fontFeatureSettings = "tnum"), Sys.tertiaryLabel)
        }
        T(question.question, IosFont.body.medium, Theme.Text.primary)
        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            question.options.forEach { o ->
                OptionRow(o, question.multiSelect, answer.selected.contains(o.label)) { toggle(o.label) }
            }
            if (question.allowCustomAnswer) {
                Row(
                    Modifier.fillMaxWidth().clip(RoundedCornerShape(10.dp))
                        .background(Theme.Surface.background.copy(alpha = 0.6f))
                        .padding(horizontal = 10.dp, vertical = 8.dp),
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Box(Modifier.width(18.dp), contentAlignment = Alignment.Center) {
                        Sym(
                            "pencil.line", IosFont.footnote,
                            if (customFocused || answer.custom.isNotEmpty()) Theme.accent else Sys.secondaryLabel,
                        )
                    }
                    Box(Modifier.weight(1f), contentAlignment = Alignment.CenterStart) {
                        if (answer.custom.isEmpty()) T("Something else…", IosFont.subheadline, Sys.tertiaryLabel, maxLines = 1)
                        BasicTextField(
                            value = answer.custom,
                            onValueChange = { v ->
                                // Typing an answer of your own clears a single-choice pick.
                                onAnswer(if (v.isNotEmpty() && !question.multiSelect) answer.copy(custom = v, selected = emptyList()) else answer.copy(custom = v))
                            },
                            modifier = Modifier.fillMaxWidth().focusRequester(focusRequester).onFocusChanged { customFocused = it.isFocused },
                            textStyle = IosFont.subheadline.copy(color = Theme.Text.primary),
                            cursorBrush = SolidColor(Theme.accent),
                            singleLine = question.isSecret,
                            minLines = 1,
                            maxLines = if (question.isSecret) 1 else 4,
                            visualTransformation = if (question.isSecret) PasswordVisualTransformation() else VisualTransformation.None,
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun OptionRow(option: UserQuestion.Option, multi: Boolean, checked: Boolean, toggle: () -> Unit) {
    val stroke by animateColorAsState(if (checked) Theme.accent else Sys.secondaryLabel.let { it.copy(alpha = it.alpha * 0.5f) }, Motion.snappy(), label = "opt-stroke")
    val fill by animateColorAsState(if (checked) Theme.accent else Color.Transparent, Motion.snappy(), label = "opt-fill")
    val rowBg by animateColorAsState(
        if (checked) Theme.accent.copy(alpha = 0.10f) else Theme.Surface.background.copy(alpha = 0.6f), Motion.snappy(), label = "opt-bg",
    )
    Row(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(10.dp)).background(rowBg)
            .pressableRow { toggle() }
            .padding(horizontal = 10.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.Top,
    ) {
        val mark = if (multi) RoundedCornerShape(5.dp) else CircleShape
        Box(
            Modifier.padding(top = 1.dp).size(18.dp).clip(mark).background(fill).border(1.5.dp, stroke, mark),
            contentAlignment = Alignment.Center,
        ) {
            if (checked) Sym("checkmark", sysFont(10, FontWeight.Bold), Color.White)
        }
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            T(option.label, if (checked) IosFont.subheadline.semibold else IosFont.subheadline, Theme.Text.primary)
            val d = option.description
            if (!d.isNullOrEmpty()) T(d, IosFont.footnote, Sys.secondaryLabel)
        }
    }
}

@Composable
private fun HeaderChip(text: String) {
    T(
        text,
        IosFont.caption.medium,
        Theme.accent,
        Modifier.clip(RoundedCornerShape(6.dp)).background(Theme.accent.copy(alpha = 0.12f)).padding(horizontal = 7.dp, vertical = 3.dp),
    )
}

// MARK: - Answered

@Composable
fun AnsweredQuestionCard(part: Part) {
    class Row(val id: Int, val header: String, val question: String, val answer: String?)

    val skipped = part.state == "output-error" || (part.output["skipped"]?.bool ?: false)
    val waiting = part.state != "output-available" && part.state != "output-error"
    val rows: List<Row> = run {
        val answers = part.output["answers"]?.obj ?: emptyMap()
        (part.input["questions"]?.array ?: emptyList()).mapIndexed { i, q ->
            val text = q["question"]?.string ?: ""
            val a = answers[text]?.string
            Row(i, q["header"]?.string ?: "", text, if (a.isNullOrEmpty()) null else a)
        }
    }

    Column(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(16.dp)).background(Theme.Surface.code).padding(vertical = 2.dp),
    ) {
        rows.forEach { r ->
            Column(
                Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 10.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                androidx.compose.foundation.layout.Row(verticalAlignment = Alignment.CenterVertically) {
                    if (r.header.isNotEmpty()) HeaderChip(r.header)
                    Spacer(Modifier.weight(1f))
                    if (r.id == 0) {
                        if (waiting) {
                            androidx.compose.foundation.layout.Row(
                                horizontalArrangement = Arrangement.spacedBy(5.dp),
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Spinner(SpinnerSize.mini)
                                T("Waiting…", IosFont.caption2, Sys.secondaryLabel)
                            }
                        } else if (skipped) {
                            T(
                                "Skipped", IosFont.caption2.medium, Sys.secondaryLabel,
                                Modifier.clip(CircleShape).background(Sys.secondaryLabel.let { it.copy(alpha = it.alpha * 0.12f) })
                                    .padding(horizontal = 7.dp, vertical = 3.dp),
                            )
                        }
                    }
                }
                T(r.question, IosFont.subheadline.pitch(20.sp), Sys.secondaryLabel)
                val a = r.answer
                if (a != null) {
                    androidx.compose.foundation.layout.Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.Top) {
                        Sym("checkmark", IosFont.caption.bold, Theme.accent, Modifier.padding(top = 2.dp))
                        T(a, IosFont.body.medium, Theme.Text.primary)
                    }
                } else if (!waiting) {
                    T("No answer", IosFont.subheadline, Sys.tertiaryLabel)
                }
            }
            if (r.id != rows.size - 1) Hairline(Modifier.padding(horizontal = 14.dp))
        }
    }
}

/** `Part.questionToolNames` */
val questionToolNames: Set<String> = setOf("AskUserQuestion", "ask_user_question")

val Part.isQuestion: Boolean get() = isTool && (toolName ?: "") in questionToolNames
