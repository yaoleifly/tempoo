// A bot's own routines and memory, on its page in Bots & Rooms: every bot
// is a first-class agent like Alma — cron jobs that wake it and post in its
// 1:1 chat or a bound chat, and its MEMORY.md, daily notes and people,
// never mixed with another bot's. Mirrors ios-native's bot detail.

package me.yetone.alma.personal

import android.app.DatePickerDialog
import android.app.TimePickerDialog
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.app.AppModel
import me.yetone.alma.chat.effortLabel
import me.yetone.alma.design.*
import me.yetone.alma.markdown.MarkdownText
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.L10n
import java.time.Instant
import java.time.LocalDate
import java.time.LocalDateTime
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale

/** The pages a bot's Routines and Memory sections push. */
internal object BotLifePage {
    private const val ROUTINE = "botroutine:"
    private const val MEMORY = "botmemory:"
    private const val NOTE = "botnote:"
    const val NEW = "new"

    fun routine(botId: String, routineId: String) = "$ROUTINE$botId/$routineId"
    fun memory(botId: String) = "$MEMORY$botId"
    fun note(botId: String, date: String) = "$NOTE$botId/$date"

    fun handles(id: String) = id.startsWith(ROUTINE) || id.startsWith(MEMORY) || id.startsWith(NOTE)

    @Composable
    fun View(app: AppModel, id: String, onBack: () -> Unit) {
        fun split(rest: String) = rest.substringBeforeLast('/') to rest.substringAfterLast('/')
        when {
            id.startsWith(ROUTINE) -> {
                val (bot, rid) = split(id.removePrefix(ROUTINE))
                BotRoutineEditorPage(app, bot, rid.takeIf { it != NEW }, onBack)
            }
            id.startsWith(MEMORY) -> BotMemoryEditorPage(app, id.removePrefix(MEMORY), onBack)
            id.startsWith(NOTE) -> {
                val (bot, date) = split(id.removePrefix(NOTE))
                BotNotePage(app, bot, date, onBack)
            }
        }
    }
}

// MARK: - Routines section

@Composable
internal fun BotRoutinesSection(app: AppModel, bot: BotProfile, channels: List<BotChannelBinding>, onOpen: (String) -> Unit) {
    val model = remember(bot.id) { app.bots.detail(bot.id) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(bot.id, app.api) { model.loadRoutines(app.api) }

    IosSection(header = "Routines", footer = if (!model.routinesSupported) "Update Alma on your computer to give this bot routines." else null) {
        if (!model.routinesLoaded) {
            Box(Modifier.fillMaxWidth().padding(16.dp), contentAlignment = Alignment.Center) { Spinner() }
            return@IosSection
        }
        ProactiveRow(app, bot, separator = true) {
            // The computer adds or removes the "Check in" routine with it.
            scope.launch { model.loadRoutines(app.api) }
        }
        model.routines.forEach { r ->
            key(r.id) {
                IosRow(onClick = { onOpen(BotLifePage.routine(bot.id, r.id)) }, separator = true) {
                    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        T(r.name, IosFont.body, if (r.enabled) Theme.Text.primary else Sys.secondaryLabel, maxLines = 1)
                        T(botRoutineSummary(r, channels), IosFont.caption, Sys.secondaryLabel, maxLines = 1)
                    }
                    Spacer(Modifier.width(12.dp))
                    IosToggle(r.enabled, { on ->
                        Haptics.selection()
                        scope.launch { model.setEnabled(r, on, app.api) }
                    }, enabled = app.status.isOnline)
                }
            }
        }
        IosRow(onClick = { if (model.routinesSupported) onOpen(BotLifePage.routine(bot.id, BotLifePage.NEW)) }, separator = false) {
            val tint = if (model.routinesSupported) Theme.accent else Sys.tertiaryLabel
            Sym("plus", 16.dp, tint)
            Spacer(Modifier.width(10.dp))
            T("New Routine", IosFont.body, tint)
        }
    }
}

/**
 * "Text you first": the bot's `proactive`. On, the computer gives it a
 * "Check in" routine that wakes it in its 1:1 chat a few times a day; it
 * only writes when something is worth saying. Deleting that routine turns
 * it off again, so the switch follows the bot list.
 */
@Composable
private fun ProactiveRow(app: AppModel, bot: BotProfile, separator: Boolean, onChanged: () -> Unit) {
    var on by remember(bot.id, bot.proactive) { mutableStateOf(bot.proactive) }
    val scope = rememberCoroutineScope()
    IosRow(separator = separator, contentPadding = PaddingValues(horizontal = 16.dp, vertical = 11.dp)) {
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            T("Text you first", IosFont.body, Theme.Text.primary)
            T(
                "A few times a day ${bot.name} looks around and texts you when something is worth saying.",
                IosFont.footnote, Sys.secondaryLabel,
            )
        }
        Spacer(Modifier.width(12.dp))
        IosToggle(on, { v ->
            val api = app.api ?: return@IosToggle
            Haptics.selection()
            on = v
            scope.launch {
                try {
                    api.updateBot(bot.id, JsonValue.of("proactive" to v))
                    app.bots.refresh(api)
                    onChanged()
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Throwable) {
                    on = !v
                    Haptics.notify(Haptics.Notify.Error)
                }
            }
        }, enabled = app.status.isOnline)
    }
}

// MARK: - Memory section

@Composable
internal fun BotMemorySection(app: AppModel, bot: BotProfile, onOpen: (String) -> Unit) {
    val model = remember(bot.id) { app.bots.detail(bot.id) }
    var query by remember(bot.id) { mutableStateOf("") }
    var hits by remember(bot.id) { mutableStateOf<List<BotMemoryHit>?>(null) }
    var searching by remember { mutableStateOf(false) }
    var allNotes by remember(bot.id) { mutableStateOf(false) }
    LaunchedEffect(bot.id, app.api) { model.loadMemory(app.api) }
    // Searched as it is typed, a beat after the last key.
    LaunchedEffect(query, bot.id) {
        val q = query.trim()
        if (q.isEmpty()) { hits = null; searching = false; return@LaunchedEffect }
        delay(300)
        val api = app.api ?: return@LaunchedEffect
        searching = true
        hits = try { api.searchBotMemory(bot.id, q) } catch (e: CancellationException) { throw e } catch (_: Throwable) { emptyList() }
        searching = false
    }

    IosSection(header = "Memory") {
        if (!model.memoryLoaded) {
            Box(Modifier.fillMaxWidth().padding(16.dp), contentAlignment = Alignment.Center) { Spinner() }
            return@IosSection
        }
        val mem = model.memory
        if (mem == null) {
            IosRow(separator = false) {
                T(
                    if (model.memorySupported) "Couldn't load memory." else "Update Alma on your computer to see this bot's memory.",
                    IosFont.footnote, Sys.secondaryLabel,
                )
            }
            return@IosSection
        }
        MemorySearchRow(query, { query = it }, searching)
        val found = hits
        if (query.isNotBlank() && found != null) {
            if (found.isEmpty()) {
                IosRow(separator = false) { T("No matches.", IosFont.footnote, Sys.secondaryLabel) }
            }
            found.forEachIndexed { i, h ->
                val date = h.noteDate
                IosRow(
                    onClick = if (date != null) ({ onOpen(BotLifePage.note(bot.id, date)) }) else null,
                    separator = i < found.lastIndex,
                ) {
                    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        T(h.text, IosFont.subheadline, Theme.Text.primary, maxLines = 3)
                        h.place?.let { T(it, IosFont.caption, Sys.secondaryLabel, maxLines = 1) }
                    }
                    if (date != null) { Spacer(Modifier.width(8.dp)); Disclosure() }
                }
            }
            return@IosSection
        }

        IosRow(onClick = { onOpen(BotLifePage.memory(bot.id)) }, separator = mem.notes.isNotEmpty() || mem.people.isNotEmpty()) {
            Sym("doc.text", 16.dp, Sys.secondaryLabel)
            Spacer(Modifier.width(12.dp))
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                T("MEMORY.md", IosFont.body, Theme.Text.primary, maxLines = 1)
                T(memoryPreview(mem.memory) ?: L10n.tr("Empty"), IosFont.caption, Sys.secondaryLabel, maxLines = 2)
            }
            Spacer(Modifier.width(8.dp))
            Disclosure()
        }
        val shown = if (allNotes) mem.notes else mem.notes.take(NOTES_SHOWN)
        shown.forEachIndexed { i, n ->
            val last = i == shown.lastIndex && mem.notes.size <= shown.size && mem.people.isEmpty()
            IosRow(onClick = { onOpen(BotLifePage.note(bot.id, n.date)) }, separator = !last, separatorInset = 44.dp) {
                Sym("calendar", 16.dp, Sys.secondaryLabel)
                Spacer(Modifier.width(12.dp))
                T(noteDateLabel(n.date), IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                T(byteSize(n.size), IosFont.subheadline, Sys.secondaryLabel, maxLines = 1)
                Spacer(Modifier.width(8.dp))
                Disclosure()
            }
        }
        if (mem.notes.size > shown.size) {
            IosRow(onClick = { allNotes = true }, separator = mem.people.isNotEmpty(), separatorInset = 44.dp) {
                Spacer(Modifier.width(28.dp))
                T("Show all ${mem.notes.size} notes", IosFont.body, Theme.accent)
            }
        }
        if (mem.people.isNotEmpty()) {
            IosRow(separator = false) {
                Sym("person.2", 16.dp, Sys.secondaryLabel)
                Spacer(Modifier.width(12.dp))
                T("People", IosFont.body, Theme.Text.primary)
                Spacer(Modifier.width(16.dp))
                T(
                    mem.people.joinToString(", ") { it.name }, IosFont.subheadline, Sys.secondaryLabel,
                    Modifier.weight(1f), maxLines = 2, align = TextAlign.End,
                )
            }
        }
    }
}

private const val NOTES_SHOWN = 5

@Composable
private fun MemorySearchRow(query: String, onChange: (String) -> Unit, searching: Boolean) {
    Box(Modifier.fillMaxWidth()) {
        Row(
            Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 10.dp)
                .clip(RoundedCornerShape(10.dp)).background(Sys.tertiaryFill)
                .padding(horizontal = 10.dp).height(36.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Sym("magnifyingglass", 14.dp, Sys.secondaryLabel)
            Spacer(Modifier.width(8.dp))
            Box(Modifier.weight(1f)) {
                if (query.isEmpty()) T("Search memory", IosFont.body, Sys.tertiaryLabel, maxLines = 1)
                BasicTextField(
                    query, onChange, Modifier.fillMaxWidth(), singleLine = true,
                    textStyle = IosFont.body.copy(color = Theme.Text.primary),
                    cursorBrush = SolidColor(Theme.accent),
                )
            }
            if (searching) Spinner(14.dp)
            else if (query.isNotEmpty()) {
                Box(Modifier.clickable(remember { MutableInteractionSource() }, null) { onChange("") }) {
                    Sym("xmark.circle.fill", 15.dp, Sys.tertiaryLabel)
                }
            }
        }
        ListSeparator(Modifier.align(Alignment.BottomStart).padding(horizontal = 16.dp))
    }
}

/** MEMORY.md's first lines that say something (no headings, no blank lines). */
internal fun memoryPreview(text: String): String? {
    val lines = text.lineSequence().map { it.trim() }
        .filter { it.isNotEmpty() && !it.startsWith("#") && it != "---" }
        .map { it.removePrefix("- ").removePrefix("* ").trim() }
        .take(2).toList()
    return lines.takeIf { it.isNotEmpty() }?.joinToString(" · ")
}

/** "Today", "Yesterday", else "Thu, Dec 18" (with the year when it isn't this one). */
internal fun noteDateLabel(
    date: String,
    today: LocalDate = LocalDate.now(),
    lang: String = L10n.lang,
    locale: Locale = Locale.getDefault(),
    chineseLocale: Locale = L10n.chineseLocale,
): String {
    val d = runCatching { LocalDate.parse(date) }.getOrNull() ?: return date
    return when (d) {
        today -> L10n.tr("Today")
        today.minusDays(1) -> L10n.tr("Yesterday")
        else -> {
            val thisYear = d.year == today.year
            when (lang) {
                "zh" -> DateTimeFormatter.ofPattern(if (thisYear) "M月d日 EEE" else "yyyy年M月d日", chineseLocale)
                "ko" -> DateTimeFormatter.ofPattern(if (thisYear) "M월 d일 (EEE)" else "yyyy년 M월 d일", Locale.KOREA)
                else -> DateTimeFormatter.ofPattern(if (thisYear) "EEE, MMM d" else "MMM d, yyyy", locale)
            }.format(d)
        }
    }
}

internal fun byteSize(n: Long): String = when {
    n < 1024 -> "$n B"
    n < 1024 * 1024 -> "%.1f KB".format(Locale.US, n / 1024.0)
    else -> "%.1f MB".format(Locale.US, n / (1024.0 * 1024.0))
}

// MARK: - Routine editor

@Composable
private fun BotRoutineEditorPage(app: AppModel, botId: String, routineId: String?, onBack: () -> Unit) {
    val model = remember(botId) { app.bots.detail(botId) }
    val bot = app.bots.bot(botId)
    val existing = routineId?.let { model.routine(it) }
    val channels = bot?.channels.orEmpty()
    // Opened before the list arrived (a link, a cold start): load it, then
    // the draft starts over from the saved routine.
    LaunchedEffect(routineId, app.api) {
        if (routineId != null && !model.routinesLoaded) model.loadRoutines(app.api)
    }
    var draft by remember(routineId, existing?.id) {
        mutableStateOf(existing?.let { BotRoutineDraft.from(it) } ?: BotRoutineDraft())
    }
    var busy by remember { mutableStateOf(false) }
    var running by remember { mutableStateOf(false) }
    var errorText by remember { mutableStateOf<String?>(null) }
    var advanced by remember(existing?.id) { mutableStateOf(draft.model != null || draft.reasoningEffort != null) }
    var confirmDelete by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val context = LocalContext.current
    val problem = draft.problem()

    fun save() {
        val api = app.api ?: return
        if (busy || problem != null) return
        busy = true
        errorText = null
        scope.launch {
            try {
                model.save(draft, existing, api)
                Haptics.notify(Haptics.Notify.Success)
                onBack()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                errorText = ErrorText.of(e, "Couldn't save the routine.")
            } finally {
                busy = false
            }
        }
    }

    Box(Modifier.fillMaxSize().background(Theme.Surface.grouped)) {
        Column(
            Modifier.fillMaxSize().glassSource().verticalScroll(rememberScrollState())
                .padding(top = 66.dp, bottom = 24.dp).iosBottomSafeArea(),
        ) {
            errorText?.let { T(it, IosFont.footnote, Theme.Text.destructive, Modifier.padding(horizontal = 24.dp, vertical = 6.dp)) }

            IosSection {
                FormInputField("Name", draft.name, { draft = draft.copy(name = it) }, placeholder = draft.effectiveName.ifEmpty { L10n.tr("Morning brief") })
                FormInputField(
                    "What to do", draft.prompt, { draft = draft.copy(prompt = it) },
                    placeholder = L10n.tr("Summarize what's new in my inbox and calendar."),
                    singleLine = false, minHeight = 96.dp, separator = false,
                )
            }

            IosSection(header = "Schedule", footer = scheduleFooter(draft)) {
                Box(Modifier.padding(horizontal = 16.dp, vertical = 12.dp)) {
                    SegmentedPicker(
                        BotRoutineDraft.Mode.entries, draft.mode,
                        label = { L10n.tr(modeLabel(it)) },
                        onSelect = { m ->
                            Haptics.selection()
                            draft = draft.copy(mode = m, at = if (m == BotRoutineDraft.Mode.Once && draft.at == null) Instant.now().plusSeconds(3600) else draft.at)
                        },
                    )
                }
                ListSeparator(Modifier.padding(horizontal = 16.dp))
                when (draft.mode) {
                    BotRoutineDraft.Mode.Daily -> IosRow(onClick = {
                        TimePickerDialog(context, { _, h, m -> draft = draft.copy(hour = h, minute = m) }, draft.hour, draft.minute,
                            android.text.format.DateFormat.is24HourFormat(context)).show()
                    }, separator = false) {
                        T("Time", IosFont.body, Theme.Text.primary, Modifier.weight(1f))
                        T("%02d:%02d".format(draft.hour, draft.minute), IosFont.body, Theme.accent)
                    }
                    BotRoutineDraft.Mode.Every -> IosRow(separator = false) {
                        T("Every", IosFont.body, Theme.Text.primary, Modifier.weight(1f))
                        var text by remember { mutableStateOf(draft.everyN.toString()) }
                        BasicTextField(
                            text,
                            { v -> text = v.filter { it.isDigit() }.take(3); draft = draft.copy(everyN = text.toIntOrNull() ?: 0) },
                            Modifier.width(52.dp).clip(RoundedCornerShape(8.dp)).background(Sys.tertiaryFill).padding(horizontal = 8.dp, vertical = 6.dp),
                            singleLine = true,
                            textStyle = IosFont.body.copy(color = Theme.Text.primary, textAlign = TextAlign.Center),
                            cursorBrush = SolidColor(Theme.accent),
                            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                        )
                        Spacer(Modifier.width(10.dp))
                        SegmentedPicker(
                            listOf('m', 'h', 'd'), draft.everyUnit,
                            label = { L10n.tr(when (it) { 'm' -> "Minutes"; 'h' -> "Hours"; else -> "Days" }) },
                            onSelect = { draft = draft.copy(everyUnit = it) },
                            modifier = Modifier.width(196.dp),
                        )
                    }
                    BotRoutineDraft.Mode.Cron -> FormInputField(
                        "Cron expression", draft.cron, { draft = draft.copy(cron = it) },
                        placeholder = "0 9 * * 1-5", monospace = true, separator = false,
                    )
                    BotRoutineDraft.Mode.Once -> IosRow(onClick = {
                        pickDateTime(context, draft.at ?: Instant.now().plusSeconds(3600)) { draft = draft.copy(at = it) }
                    }, separator = false) {
                        T("Date & Time", IosFont.body, Theme.Text.primary, Modifier.weight(1f))
                        val at = draft.at
                        T(
                            at?.let { DateTimeFormatter.ofPattern("MMM d, HH:mm", Locale.getDefault()).format(it.atZone(ZoneId.systemDefault())) } ?: "—",
                            IosFont.body, Theme.accent,
                        )
                    }
                }
            }

            // Only a bot with bound chats has a choice to make.
            if (channels.isNotEmpty()) {
                IosSection(header = "Deliver To") {
                    val dm = !draft.toChannel
                    IosRow(onClick = { draft = draft.copy(deliverTo = null, deliveryPlatform = null) }, separator = true) {
                        T("1:1 Chat", IosFont.body, Theme.Text.primary, Modifier.weight(1f))
                        if (dm) Sym("checkmark", 15.dp, Theme.accent)
                    }
                    channels.forEachIndexed { i, ch ->
                        val on = draft.deliverTo == ch.chatId && (draft.deliveryPlatform == null || draft.deliveryPlatform == ch.platform)
                        IosRow(onClick = { draft = draft.copy(deliverTo = ch.chatId, deliveryPlatform = ch.platform) }, separator = i < channels.lastIndex) {
                            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                T(ch.displayName, IosFont.body, Theme.Text.primary, maxLines = 1)
                                T(botPlatformLabel(ch.platform), IosFont.caption, Sys.secondaryLabel, maxLines = 1)
                            }
                            if (on) Sym("checkmark", 15.dp, Theme.accent)
                        }
                    }
                }
            }

            IosSection {
                val turn by animateFloatAsState(if (advanced) 90f else 0f, tween(200, easing = Motion.enter), label = "adv")
                IosRow(onClick = { advanced = !advanced }, separator = advanced) {
                    T("Advanced", IosFont.body, Theme.Text.primary, Modifier.weight(1f))
                    DisclosureChevron(Modifier.graphicsLayer { rotationZ = turn })
                }
                AnimatedVisibility(
                    advanced,
                    enter = expandVertically(tween(220, easing = Motion.enter)) + fadeIn(tween(220, easing = Motion.enter)),
                    exit = shrinkVertically(tween(160, easing = Motion.enter)) + fadeOut(tween(120, easing = Motion.enter)),
                ) {
                    Column {
                        RoutineModelRow(app, bot, draft) { draft = draft.copy(model = it, reasoningEffort = draft.reasoningEffort) }
                        RoutineEffortRow(app, draft) { draft = draft.copy(reasoningEffort = it) }
                    }
                }
            }

            if (existing != null) {
                IosSection {
                    IosRow(onClick = {
                        val api = app.api ?: return@IosRow
                        if (running) return@IosRow
                        running = true
                        errorText = null
                        Haptics.impact(Haptics.Impact.Light)
                        scope.launch {
                            try {
                                api.runRoutineNow(existing.id)
                                Haptics.notify(Haptics.Notify.Success)
                            } catch (e: CancellationException) {
                                throw e
                            } catch (e: Throwable) {
                                errorText = ErrorText.of(e, "Couldn't run the routine.")
                            } finally {
                                running = false
                            }
                        }
                    }, separator = true) {
                        T("Run Now", IosFont.body, if (app.status.isOnline) Theme.accent else Sys.tertiaryLabel, Modifier.weight(1f))
                        if (running) Spinner(14.dp)
                    }
                    IosRow(onClick = { confirmDelete = true }, separator = false) {
                        T("Delete Routine", IosFont.body, Sys.red)
                    }
                }
            }
        }

        NavBar(
            title = { NavTitle(if (existing == null) L10n.tr("New Routine") else existing.name) },
            modifier = Modifier.consumeWindowInsets(WindowInsets.statusBars),
            scrollEdge = Theme.Surface.grouped,
            inSheet = true,
            leading = { NavCircleButton("chevron.left", "Back") { onBack() } },
            trailing = {
                NavTextButton("Save", prominent = true, enabled = problem == null && !busy && app.status.isOnline) { save() }
            },
        )
    }

    if (confirmDelete && existing != null) {
        IosConfirmationDialog(
            title = "Delete “${existing.name}”?",
            buttons = listOf(
                AlertButton("Cancel", AlertButton.Role.Cancel),
                AlertButton("Delete Routine", AlertButton.Role.Destructive) {
                    val api = app.api ?: return@AlertButton
                    scope.launch {
                        try {
                            model.delete(existing, api)
                            app.bots.refresh(api)
                            onBack()
                        } catch (e: CancellationException) {
                            throw e
                        } catch (e: Throwable) {
                            errorText = ErrorText.of(e, "Couldn't delete the routine.")
                        }
                    }
                },
            ),
            onDismiss = { confirmDelete = false },
        )
    }
}

private fun modeLabel(m: BotRoutineDraft.Mode) = when (m) {
    BotRoutineDraft.Mode.Daily -> "Daily"
    BotRoutineDraft.Mode.Every -> "Every"
    BotRoutineDraft.Mode.Cron -> "Cron"
    BotRoutineDraft.Mode.Once -> "Once"
}

/** A cron line said back in words, or what is wrong with it; nothing for the plain modes. */
private fun scheduleFooter(d: BotRoutineDraft): String? = when {
    d.mode == BotRoutineDraft.Mode.Cron && CronExpr.parse(d.schedule) == null -> "Not a cron expression"
    d.mode == BotRoutineDraft.Mode.Cron -> RoutineSchedule.describe(d.preview())
    d.mode == BotRoutineDraft.Mode.Once && d.at?.isAfter(Instant.now()) != true -> "Pick a time in the future"
    else -> null
}

@Composable
private fun RoutineModelRow(app: AppModel, bot: BotProfile?, draft: BotRoutineDraft, onPick: (String?) -> Unit) {
    var menu by remember { mutableStateOf(false) }
    val label = draft.model?.let { id -> app.models.firstOrNull { it.id == id }?.name ?: id } ?: L10n.tr("Bot's default")
    IosRow(onClick = { menu = true }, separator = true) {
        T("Model", IosFont.body, Theme.Text.primary, Modifier.weight(1f))
        Box {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                T(label, IosFont.body, Sys.secondaryLabel, maxLines = 1)
                Sym("chevron.up.chevron.down", 11.dp, Sys.secondaryLabel)
            }
            IosMenu(
                menu, { menu = false },
                buildList {
                    add(MenuItem(L10n.tr("Bot's default"), checked = draft.model == null, subtitle = bot?.model) { onPick(null) })
                    app.models.forEach { m -> add(MenuItem(m.name, checked = draft.model == m.id, subtitle = m.providerName) { onPick(m.id) }) }
                },
                alignment = Alignment.TopEnd, width = 260.dp, tint = Theme.Text.primary,
            )
        }
    }
}

@Composable
private fun RoutineEffortRow(app: AppModel, draft: BotRoutineDraft, onPick: (String?) -> Unit) {
    var menu by remember { mutableStateOf(false) }
    val options = routineEffortOptions(draft.preview().copy(model = draft.model, reasoningEffort = draft.reasoningEffort), app.models)
    IosRow(onClick = { menu = true }, separator = false) {
        T("Thinking", IosFont.body, Theme.Text.primary, Modifier.weight(1f))
        Box {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                T(draft.reasoningEffort?.let { effortLabel(it) } ?: L10n.tr("Automatic"), IosFont.body, Sys.secondaryLabel, maxLines = 1)
                Sym("chevron.up.chevron.down", 11.dp, Sys.secondaryLabel)
            }
            IosMenu(
                menu, { menu = false },
                buildList {
                    add(MenuItem(L10n.tr("Automatic"), checked = draft.reasoningEffort == null) { onPick(null) })
                    options.forEach { level -> add(MenuItem(effortLabel(level), checked = draft.reasoningEffort == level) { onPick(level) }) }
                },
                alignment = Alignment.TopEnd, width = 180.dp, tint = Theme.Text.primary,
            )
        }
    }
}

/** A date, then a time, from the platform pickers; never before now. */
private fun pickDateTime(context: android.content.Context, initial: Instant, done: (Instant) -> Unit) {
    val zone = ZoneId.systemDefault()
    val start = LocalDateTime.ofInstant(initial, zone)
    DatePickerDialog(context, { _, y, m, d ->
        TimePickerDialog(context, { _, h, min ->
            done(LocalDateTime.of(y, m + 1, d, h, min).atZone(zone).toInstant())
        }, start.hour, start.minute, android.text.format.DateFormat.is24HourFormat(context)).show()
    }, start.year, start.monthValue - 1, start.dayOfMonth).apply {
        datePicker.minDate = System.currentTimeMillis() - 1000
    }.show()
}

// MARK: - MEMORY.md and daily notes

@Composable
private fun BotMemoryEditorPage(app: AppModel, botId: String, onBack: () -> Unit) {
    val model = remember(botId) { app.bots.detail(botId) }
    val saved = model.memory?.memory ?: ""
    var text by remember(botId) { mutableStateOf(saved) }
    var busy by remember { mutableStateOf(false) }
    var errorText by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(botId) {
        if (model.memory == null) {
            model.loadMemory(app.api)
            text = model.memory?.memory ?: ""
        }
    }

    Box(Modifier.fillMaxSize().background(Theme.Surface.grouped)) {
        Column(
            Modifier.fillMaxSize().glassSource().verticalScroll(rememberScrollState())
                .padding(top = 66.dp, bottom = 24.dp).iosBottomSafeArea(),
        ) {
            errorText?.let { T(it, IosFont.footnote, Theme.Text.destructive, Modifier.padding(horizontal = 24.dp, vertical = 6.dp)) }
            IosSection(footer = model.memory?.memoryPath?.takeIf { it.isNotEmpty() }) {
                Box(Modifier.fillMaxWidth().heightIn(min = 360.dp).padding(horizontal = 16.dp, vertical = 12.dp)) {
                    if (text.isEmpty()) T("Things this bot should always remember.", IosFont.footnote.copy(fontFamily = FontFamily.Monospace), Sys.tertiaryLabel)
                    BasicTextField(
                        text, { text = it }, Modifier.fillMaxWidth(),
                        textStyle = IosFont.footnote.copy(fontFamily = FontFamily.Monospace, color = Theme.Text.primary),
                        cursorBrush = SolidColor(Theme.accent),
                    )
                }
            }
        }
        NavBar(
            title = { NavTitle("MEMORY.md") },
            modifier = Modifier.consumeWindowInsets(WindowInsets.statusBars),
            scrollEdge = Theme.Surface.grouped,
            inSheet = true,
            leading = { NavCircleButton("chevron.left", "Back") { onBack() } },
            trailing = {
                NavTextButton("Save", prominent = true, enabled = text != saved && !busy && app.status.isOnline) {
                    val api = app.api ?: return@NavTextButton
                    busy = true
                    errorText = null
                    scope.launch {
                        try {
                            model.saveMemory(text, api)
                            Haptics.notify(Haptics.Notify.Success)
                            onBack()
                        } catch (e: CancellationException) {
                            throw e
                        } catch (e: Throwable) {
                            errorText = ErrorText.of(e, "Couldn't save memory.")
                        } finally {
                            busy = false
                        }
                    }
                }
            },
        )
    }
}

@Composable
private fun BotNotePage(app: AppModel, botId: String, date: String, onBack: () -> Unit) {
    var content by remember(botId, date) { mutableStateOf<String?>(null) }
    var failed by remember(botId, date) { mutableStateOf<String?>(null) }
    LaunchedEffect(botId, date, app.api) {
        val api = app.api ?: return@LaunchedEffect
        try {
            content = api.botMemoryNote(botId, date) ?: ""
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            failed = ErrorText.of(e, "Couldn't load the note.")
        }
    }

    Box(Modifier.fillMaxSize().background(Theme.Surface.grouped)) {
        Column(
            Modifier.fillMaxSize().glassSource().verticalScroll(rememberScrollState())
                .padding(top = 66.dp, bottom = 24.dp).iosBottomSafeArea(),
        ) {
            val text = content
            when {
                failed != null -> T(failed!!, IosFont.footnote, Theme.Text.destructive, Modifier.padding(horizontal = 24.dp, vertical = 6.dp))
                text == null -> Box(Modifier.fillMaxWidth().padding(32.dp), contentAlignment = Alignment.Center) { Spinner() }
                text.isBlank() -> T("Nothing written that day.", IosFont.body, Sys.secondaryLabel, Modifier.padding(horizontal = 24.dp, vertical = 12.dp))
                else -> IosSection {
                    SelectionContainer {
                        Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 14.dp)) { MarkdownText(text) }
                    }
                }
            }
        }
        NavBar(
            title = { NavTitle(noteDateLabel(date)) },
            modifier = Modifier.consumeWindowInsets(WindowInsets.statusBars),
            scrollEdge = Theme.Surface.grouped,
            inSheet = true,
            leading = { NavCircleButton("chevron.left", "Back") { onBack() } },
        )
    }
}
