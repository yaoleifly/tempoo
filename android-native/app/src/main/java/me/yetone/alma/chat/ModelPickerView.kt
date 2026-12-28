// The model sheet: a plain, searchable list (favorites, then providers).
// The model in use sits in a soft highlight with its thinking level beside
// it — a dot meter and the level's name — and the level opens its own page
// with a dot slider. It also sits pinned at the top, and picking a model
// that thinks goes straight to its level (Discord: jym, watsonldac). Port
// of Chat/ModelPickerView.swift.

package me.yetone.alma.chat

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.core.CubicBezierEasing
import androidx.compose.animation.core.animateDpAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInHorizontally
import androidx.compose.animation.slideOutHorizontally
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectDragGestures
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.*
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.L10n

/**
 * [threadId]/[threadModel]: the open chat, when there is one — picking then
 * switches that chat, not just the default for new chats. [threadEffort]:
 * the open chat's own thinking level; picking one switches that chat.
 */
@Composable
fun ModelPickerView(
    threadId: String? = null,
    threadModel: String? = null,
    threadEffort: String? = null,
    threadSpeed: ComposerSpeed? = null,
    onDismiss: () -> Unit,
) {
    val app = LocalApp.current ?: return
    var effortOverride by remember { mutableStateOf<String?>(null) }
    var speedOverride by remember { mutableStateOf<ComposerSpeed?>(null) }
    // The model picked while the sheet is open (it then shows its level).
    var picked by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(Unit) { app.refreshModels(); app.refreshSettings() }
    val effort = effortOverride ?: threadEffort ?: app.reasoningEffort ?: "medium"
    val currentId = picked ?: threadModel ?: app.selectedModel
    // The speed as the next turn runs: the chat's choice, else the last one
    // made, else the model's own default tier.
    val speed = speedOverride ?: threadSpeed ?: app.composerSpeed
        ?: if (app.models.firstOrNull { it.id == currentId }?.fastByDefault == true) ComposerSpeed.Fast else ComposerSpeed.Standard
    ModelSheet(
        models = app.models,
        favorites = app.settings.favoriteModels,
        currentId = currentId,
        effort = effort,
        speed = speed,
        onSpeed = { to ->
            speedOverride = to
            app.updateSpeed(to)
            if (threadId != null) app.scope.launch { app.setThreadSpeed(threadId, to) }
        },
        onPick = { id ->
            picked = id
            app.updateSelectedModel(id)
            if (threadId != null) app.scope.launch { app.setThreadModel(threadId, id) }
        },
        onEffort = { level ->
            effortOverride = level
            app.updateReasoningEffort(level)
            if (threadId != null) app.scope.launch { app.setThreadEffort(threadId, level) }
        },
        onDismiss = onDismiss,
    )
}

/** The sheet itself, with no app behind it: [onPick] a model, [onEffort] a
 *  level. [startOnEffort]: open on the thinking-level page (screenshots). */
@Composable
fun ModelSheet(
    models: List<ModelInfo>,
    favorites: List<String>,
    currentId: String?,
    effort: String,
    onPick: (String) -> Unit,
    onEffort: (String) -> Unit,
    onDismiss: () -> Unit,
    startOnEffort: Boolean = false,
    speed: ComposerSpeed = ComposerSpeed.Standard,
    onSpeed: (ComposerSpeed) -> Unit = {},
) {
    var query by remember { mutableStateOf("") }
    var onEffortPage by remember { mutableStateOf(startOnEffort) }

    val selected = models.firstOrNull { it.id == currentId }
    val grouped = (if (query.isBlank() && selected != null) listOf(ModelGroup("current", "Current", listOf(selected))) else emptyList()) +
        ModelGroup.of(models, favorites, query)

    // Names a provider lists for more than one model (one model from several
    // vendors in a router): those rows say which one they are.
    val shared = remember(models) { ModelRowText.sharedNames(models) }

    // A favorite is listed twice; only its first row is highlighted.
    val highlightKey = grouped.firstOrNull { g -> g.models.any { it.id == currentId } }?.key
    val setEffort: (String) -> Unit = { level ->
        if (level != effort) {
            Haptics.selection()
            onEffort(level)
        }
    }

    val navBottom = WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()
    val searchBottom = maxOf(28.dp, navBottom + 4.dp)
    IosSheet(onDismiss = onDismiss, background = Theme.Surface.background) {
        // The sheet's inline bar: × (or ‹ on the level page), the title.
        Box(Modifier.fillMaxWidth().padding(top = 2.dp).height(44.dp).padding(horizontal = 16.dp)) {
            Box(Modifier.align(Alignment.Center).padding(horizontal = 48.dp)) { NavTitle(if (onEffortPage) selected?.name ?: "Thinking" else "Model") }
            Box(Modifier.align(Alignment.CenterStart)) {
                if (onEffortPage) NavCircleButton("chevron.left", "Back") { onEffortPage = false }
                else NavCircleButton("xmark", "Close") { onDismiss() }
            }
            if (onEffortPage) Box(Modifier.align(Alignment.CenterEnd).testTag("effortDone")) {
                NavCircleButton("checkmark", "Done") { onDismiss() }
            }
        }
        val easing = CubicBezierEasing(0.77f, 0f, 0.175f, 1f)
        AnimatedContent(
            onEffortPage,
            transitionSpec = {
                val dir = if (targetState) 1 else -1
                (slideInHorizontally(tween(280, easing = easing)) { it * dir / 3 } + fadeIn(tween(200, easing = me.yetone.alma.design.Motion.enter)))
                    .togetherWith(slideOutHorizontally(tween(240, easing = easing)) { -it * dir / 3 } + fadeOut(tween(160, easing = me.yetone.alma.design.Motion.enter)))
            },
            label = "model-page",
            modifier = Modifier.fillMaxWidth().weight(1f, fill = false),
        ) { effortPage ->
            if (effortPage && selected != null) {
                EffortPage(modelLevels(selected), effort, setEffort, if (selected.fast) speed else null, selected.ultrafast) { to ->
                    if (to != speed) { Haptics.selection(); onSpeed(to) }
                }
            } else Box(Modifier.fillMaxWidth()) {
                LazyColumn(Modifier.fillMaxWidth(), contentPadding = PaddingValues(top = 4.dp, bottom = searchBottom + 48.dp + 12.dp)) {
                    grouped.forEach { group ->
                        item("h:" + group.key) {
                            T(group.title, IosFont.footnote.weight(FontWeight.Medium), Theme.Text.secondary,
                                Modifier.padding(start = 22.dp, end = 22.dp, top = 14.dp, bottom = 6.dp))
                        }
                        group.models.forEach { m ->
                            item(group.key + "/" + m.id) {
                                val isCurrent = m.id == currentId && group.key == highlightKey
                                ModelRow(m, isCurrent, effort, ModelRowText.of(m, shared),
                                    onPick = {
                                        if (m.id == currentId) {
                                            if (m.reasoning) onEffortPage = true
                                        } else {
                                            onPick(m.id)
                                            Haptics.selection()
                                            if (!m.reasoning) onDismiss()
                                            else {
                                                // A model that thinks: its level next, so a
                                                // switch and a level are one trip.
                                                val levels = modelLevels(m)
                                                if (effort !in levels) onEffort(if ("medium" in levels) "medium" else levels[levels.size / 2])
                                                onEffortPage = true
                                            }
                                        }
                                    },
                                    onEffort = { onEffortPage = true },
                                )
                            }
                        }
                        // Fast sits under the model in use, the way the
                        // Mac's composer offers it (Discord: Blues).
                        if (group.key == "current" && selected?.fast == true) {
                            item("current/fast") {
                                SpeedRow(
                                    speed, selected.ultrafast, { to -> if (to != speed) { Haptics.selection(); onSpeed(to) } },
                                    Modifier.padding(horizontal = 22.dp, vertical = 1.dp).testTag("modelFast"),
                                )
                            }
                        }
                    }
                }
                // The soft scroll edge under the field.
                val edge = Theme.Surface.background
                Box(
                    Modifier.align(Alignment.BottomCenter).fillMaxWidth().height(105.dp)
                        .background(androidx.compose.ui.graphics.Brush.verticalGradient(listOf(edge.copy(alpha = 0f), edge.copy(alpha = 0.9f)))),
                )
                SearchField(
                    query, { query = it }, "Search models",
                    Modifier.align(Alignment.BottomCenter).padding(horizontal = 28.dp).padding(bottom = searchBottom),
                    height = 48.dp,
                )
            }
        }
    }
}

@Composable
private fun ModelRow(m: ModelInfo, isCurrent: Boolean, effort: String, text: ModelRowText, onPick: () -> Unit, onEffort: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 1.dp)
            .clip(RoundedCornerShape(14.dp))
            .then(if (isCurrent) Modifier.background(Theme.Surface.inlineCode) else Modifier)
            .heightIn(min = 48.dp)
            .padding(horizontal = 14.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        // The whole name, wrapped rather than cut, and under it what tells
        // it from another of the same name (ModelRowText; X: @iamforu_).
        Column(
            Modifier.weight(1f).heightIn(min = 48.dp).pressableRow(onClick = onPick).padding(vertical = 6.dp),
            verticalArrangement = Arrangement.spacedBy(1.dp, Alignment.CenterVertically),
        ) {
            T(text.title, if (isCurrent) IosFont.body.semibold else IosFont.body, Theme.Text.primary, maxLines = 2)
            text.detail?.let { T(it, IosFont.footnote, Theme.Text.secondary, maxLines = 1, overflow = androidx.compose.ui.text.style.TextOverflow.MiddleEllipsis) }
        }
        if (isCurrent && m.reasoning) {
            val label = effortLabel(effort)
            Row(
                Modifier.heightIn(min = 48.dp).pressableRow(onClick = onEffort).testTag("modelEffort")
                    .semantics { contentDescription = L10n.tr("Thinking"); stateDescription = label },
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                EffortMeter(modelLevels(m), effort)
                T(label, IosFont.subheadline, Theme.Text.secondary)
                Sym("chevron.right", IosFont.caption.semibold, Theme.Text.tertiary)
            }
        }
    }
}

/** A titled run of a model list (iOS ModelPickerView.groups). */
internal class ModelGroup(val key: String, val title: String, val models: List<ModelInfo>) {
    companion object {
        /** Favorites first (as starred on the Mac), then providers A→Z. A starred
         *  model also stays in its provider's section, like the Mac picker. */
        fun of(models: List<ModelInfo>, favorites: List<String>, query: String): List<ModelGroup> {
            val q = query.trim().lowercase()
            val filtered = if (q.isEmpty()) models else models.filter {
                it.name.lowercase().contains(q) || it.modelId.lowercase().contains(q) || it.providerName.lowercase().contains(q)
            }
            val byId = LinkedHashMap<String, ModelInfo>().apply { filtered.forEach { putIfAbsent(it.id, it) } }
            val favs = favorites.mapNotNull { byId[it] }
            val dict = filtered.groupBy { it.providerName }
            val providers = dict.keys.sorted().map { ModelGroup("provider:$it", it, dict.getValue(it)) }
            return if (favs.isEmpty()) providers else listOf(ModelGroup("favorites", "Favorites", favs)) + providers
        }
    }
}

/**
 * What a picker row says: the model's name and, under it, what tells it from
 * another of the same name (iOS ModelPickerView.rowText). A router like
 * Magpie lists one model from several vendors: its "<name> · <source>" label
 * lost the source to the row's one line, and two models of one name read as
 * the same row (X: @iamforu_). The source goes on its own line, and a name
 * its provider lists twice shows the model's id there too.
 */
internal data class ModelRowText(val title: String, val detail: String?) {
    companion object {
        fun of(m: ModelInfo, shared: Set<String>): ModelRowText {
            var title = m.name
            var detail: String? = null
            val i = m.name.indexOf(" · ")
            if (i > 0) {
                title = m.name.substring(0, i)
                detail = m.name.substring(i + 3).trim()
            }
            if (key(m) in shared && m.modelId != title) detail = detail?.let { "$it · ${m.modelId}" } ?: m.modelId
            if (detail.isNullOrEmpty() || detail == title) detail = null
            return ModelRowText(title, detail)
        }

        /** The names a provider lists for more than one model. */
        fun sharedNames(models: List<ModelInfo>): Set<String> {
            val seen = HashSet<String>()
            val shared = HashSet<String>()
            for (m in models) if (!seen.add(key(m))) shared.add(key(m))
            return shared
        }

        private fun key(m: ModelInfo) = m.providerId + "\u0001" + m.name
    }
}

internal fun modelLevels(m: ModelInfo): List<String> = m.reasoningLevels.ifEmpty { listOf("low", "medium", "high") }

internal fun effortLabel(level: String): String = when (level) {
    "none", "off" -> L10n.tr("Off")
    "minimal" -> L10n.tr("Minimal")
    "low" -> L10n.tr("Low")
    "medium" -> L10n.tr("Medium")
    "high" -> L10n.tr("High")
    "xhigh" -> L10n.tr("Extra high")
    "max" -> L10n.tr("Max")
    "ultra" -> L10n.tr("Ultra")
    "persistent" -> L10n.tr("Persistent")
    else -> level.replaceFirstChar { it.uppercase() }
}

/** A row of dots, lit up to the level in use. */
@Composable
private fun EffortMeter(levels: List<String>, selection: String) {
    val at = levels.indexOf(selection).coerceAtLeast(0)
    Row(horizontalArrangement = Arrangement.spacedBy(3.dp), verticalAlignment = Alignment.CenterVertically) {
        levels.indices.forEach { i ->
            val w by animateDpAsState(if (i == at) 12.dp else 5.dp, Motion.snappy(), label = "dot")
            Box(
                Modifier.size(w, 5.dp).clip(CircleShape)
                    .background(if (i <= at) Theme.Text.primary else Theme.Text.tertiary.copy(alpha = 0.45f)),
            )
        }
    }
}

/** The thinking level on its own page: its name over a dot slider. */
@Composable
private fun EffortPage(levels: List<String>, selection: String, onSelect: (String) -> Unit, speed: ComposerSpeed? = null, ultrafast: Boolean = false, onSpeed: (ComposerSpeed) -> Unit = {}) {
    var current by remember { mutableStateOf(if (selection in levels) selection else levels.first()) }
    Column(
        Modifier.fillMaxWidth().padding(horizontal = 24.dp).padding(top = 28.dp, bottom = 48.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(20.dp),
    ) {
        Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(2.dp)) {
            T("Recommended", IosFont.caption, Theme.Text.secondary.copy(alpha = if (current == "medium") 1f else 0f))
            T(effortLabel(current), IosFont.title3.semibold, Theme.Text.primary)
        }
        EffortSlider(levels, current) { l -> current = l; onSelect(l) }
        T(
            "Higher levels think longer before answering: better on hard problems, slower, and they use more of your usage.",
            IosFont.footnote, Theme.Text.secondary, Modifier.padding(horizontal = 12.dp), align = TextAlign.Center,
        )
        // Picking a model that thinks lands here, so its Fast switch is
        // here too, as in the Mac's thinking popover (Discord: tangcuyu).
        if (speed != null) SpeedRow(speed, ultrafast, onSpeed, Modifier.padding(top = 8.dp).testTag("effortFast"))
    }
}

/** Evenly spaced stops with a dark pill from the start to the one chosen. */
@Composable
private fun EffortSlider(levels: List<String>, selection: String, onSelect: (String) -> Unit) {
    var width by remember { mutableIntStateOf(1) }
    val n = levels.size.coerceAtLeast(1)
    val at = levels.indexOf(selection).coerceAtLeast(0)
    val reduce = LocalReduceMotion.current
    val fill by animateDpAsState(
        with(androidx.compose.ui.platform.LocalDensity.current) { (width.toFloat() / n * (at + 1)).toDp() },
        if (reduce) tween(0) else tween(200, easing = CubicBezierEasing(0.23f, 1f, 0.32f, 1f)),
        label = "effort-fill",
    )
    val pick: (Float) -> Unit = { x ->
        val i = (x / (width.toFloat() / n)).toInt().coerceIn(0, n - 1)
        if (levels[i] != selection) onSelect(levels[i])
    }
    Box(
        Modifier.fillMaxWidth().height(44.dp).clip(CircleShape).background(Theme.Surface.inlineCode)
            .onSizeChanged { width = it.width.coerceAtLeast(1) }
            .pointerInput(levels, selection) { detectTapGestures { pick(it.x) } }
            .pointerInput(levels, selection) { detectDragGestures { c, _ -> pick(c.position.x) } }
            .testTag("effortSlider")
            .semantics { contentDescription = L10n.tr("Thinking"); stateDescription = effortLabel(selection) },
    ) {
        Box(Modifier.fillMaxHeight().width(fill).clip(CircleShape).background(Theme.Personal.primary))
        Row(Modifier.fillMaxSize()) {
            levels.indices.forEach { i ->
                Box(Modifier.weight(1f).fillMaxHeight(), contentAlignment = Alignment.Center) {
                    val d = if (i == at) 7.dp else 5.dp
                    Box(Modifier.size(d).clip(CircleShape).background(if (i <= at) Theme.Personal.onPrimary else Theme.Text.secondary))
                }
            }
        }
    }
}
