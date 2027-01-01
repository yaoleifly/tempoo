// Settings → Tool Model, and Live translation → Model (iOS
// Settings/BackgroundModel.swift): the computer's two models that work
// behind the chats. They could only be set on the computer, so with the
// phone alone a slow or unpaid tool model stayed as it was (Discord: ajian).
package me.yetone.alma.settings

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import me.yetone.alma.app.AppModel
import me.yetone.alma.chat.LiveTranslator
import me.yetone.alma.chat.ModelGroup
import me.yetone.alma.chat.ModelInfo
import me.yetone.alma.chat.ModelRowText
import me.yetone.alma.design.*
import me.yetone.alma.networking.AppSettings
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.Haptics

enum class BackgroundModel(
    /** The settings group that holds it, as "model". */
    val group: String,
    val title: String,
    /** The page's first row and the setting's value when none is set. */
    val none: String,
) {
    /** Titles, memory and the other background tasks (desktop Settings →
     *  General → Models → Tool Model). None set: the computer picks one. */
    Tool("toolModel", "Tool model", "Automatic"),

    /** Agents' replies in the reader's language. None set: the tool model. */
    Translation("liveTranslation", "Model", "Tool model");

    /** The page's own title, away from the section that gives "Model" its
     *  meaning. */
    val pageTitle: String get() = if (this == Tool) title else "Live translation"

    /** What PUT /api/settings sends: that one key, so the group's others
     *  (the translation's languages) stay. "" is none, as on the desktop. */
    fun body(id: String?): JsonValue = JsonValue.of(group to JsonValue.of("model" to (id ?: "")))

    fun of(s: AppSettings): String? = if (this == Tool) s.toolModel else s.translationModel

    fun put(s: AppSettings, id: String?): AppSettings =
        if (this == Tool) s.copy(toolModel = id) else s.copy(translationModel = id)

    /** The setting's value in the settings list. */
    fun value(s: AppSettings, models: List<ModelInfo>): String = of(s)?.let { name(it, models) } ?: none

    companion object {
        /** A model's name, or its id without the provider when the phone doesn't
         *  list it: the computer also offers models its chats don't. */
        fun name(id: String, models: List<ModelInfo>): String =
            models.firstOrNull { it.id == id }?.let { ModelRowText.of(it, emptySet()).title }
                ?: id.substringAfter(':').ifEmpty { id }

        /** An ACP agent answers chats only (desktop a2PickModels). */
        fun offered(models: List<ModelInfo>): List<ModelInfo> = models.filter { !it.agent }
    }
}

/** The setting's row: its name, what it is set to, and the list behind it. */
@Composable
internal fun BackgroundModelRow(app: AppModel, kind: BackgroundModel, separator: Boolean = false, open: (BackgroundModel) -> Unit) {
    IosRow(onClick = { open(kind) }, separator = separator) {
        T(kind.title, IosFont.body, Theme.Text.primary, maxLines = 1)
        Spacer(Modifier.width(SettingsGrid.valueGapX))
        T(
            if (app.settingsKnown) kind.value(app.settings, app.models) else "",
            IosFont.body, Sys.secondaryLabel, Modifier.weight(1f), maxLines = 1,
            align = TextAlign.End, overflow = TextOverflow.MiddleEllipsis,
        )
        Spacer(Modifier.width(SettingsGrid.accessoryGapX))
        Disclosure()
    }
}

@Composable
internal fun BackgroundModelPicker(app: AppModel, kind: BackgroundModel) {
    val nav = LocalNav.current
    var query by remember { mutableStateOf("") }
    LaunchedEffect(Unit) {
        LiveTranslator.refreshModel()
        app.refreshModels()
        app.refreshSettings()
    }
    val offered = remember(app.models) { BackgroundModel.offered(app.models) }
    val shared = remember(offered) { ModelRowText.sharedNames(offered) }
    val groups = remember(offered, app.settings.favoriteModels, query) { ModelGroup.of(offered, app.settings.favoriteModels, query) }
    val current = kind.of(app.settings)

    // The model that works while none is set here, where the computer says
    // (GET /api/translate/live/model follows the same order).
    val standIn = LiveTranslator.model?.let { live ->
        live.model?.takeIf { live.from == "toolModelAuto" || (kind == BackgroundModel.Translation && live.from == "toolModel") }
            ?.ifEmpty { null }?.let { BackgroundModel.name(it, app.models) }
    }
    fun pick(id: String?) {
        Haptics.selection()
        if (id != current) app.setBackgroundModel(kind, id)
        nav?.pop()
    }

    val fill = LocalSectionFill.current ?: Theme.Surface.cell
    val navBottom = WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()
    val searchBottom = maxOf(28.dp, navBottom + 4.dp)
    Box(Modifier.fillMaxSize().background(Theme.Surface.grouped)) {
        // The rows a list of a few hundred shows, not all of them: a section
        // is one run of rows, its first and last with the card's corners.
        LazyColumn(
            Modifier.fillMaxSize().glassSource(),
            contentPadding = PaddingValues(
                top = SettingsGrid.sheetTop + SettingsGrid.navBarH + SettingsGrid.pushedTop,
                bottom = searchBottom + 48.dp + 12.dp,
            ),
        ) {
            if (query.isBlank()) {
                item("none") {
                    val unlisted = current?.takeIf { id -> offered.none { it.id == id } }
                    IosSection(
                        footer = if (offered.isEmpty() && app.models.isNotEmpty()) "ACP agents can't run background tasks. Add an API provider to pick a tool model." else null,
                    ) {
                        ChoiceRow(kind.none, standIn, current == null, separator = unlisted != null) { pick(null) }
                        if (unlisted != null) ChoiceRow(BackgroundModel.name(unlisted, app.models), null, true, separator = false) { nav?.pop() }
                    }
                }
            }
            if (groups.isEmpty() && query.isNotBlank()) {
                item("nothing") {
                    T("No results", IosFont.subheadline, Theme.Text.secondary, Modifier.fillMaxWidth().padding(24.dp), align = TextAlign.Center)
                }
            }
            groups.forEach { group ->
                item("h:" + group.key) {
                    T(
                        group.title, IosFont.headline.copy(fontWeight = FontWeight.Medium), Theme.Text.secondary,
                        Modifier.padding(horizontal = SettingsGrid.pagePadX + SettingsGrid.cardPadX)
                            .padding(top = SettingsGrid.headerTop, bottom = SettingsGrid.headerBottom),
                    )
                }
                val last = group.models.lastIndex
                itemsIndexed(group.models, key = { _, m -> group.key + "/" + m.id }) { i, m ->
                    val text = ModelRowText.of(m, shared)
                    val top = if (i == 0) SettingsGrid.cardRadius else 0.dp
                    val bottom = if (i == last) SettingsGrid.cardRadius else 0.dp
                    Box(
                        Modifier.padding(horizontal = SettingsGrid.pagePadX)
                            .clip(RoundedCornerShape(top, top, bottom, bottom)).background(fill),
                    ) {
                        ChoiceRow(text.title, text.detail, m.id == current, separator = i < last) { pick(m.id) }
                    }
                }
                item("e:" + group.key) { Spacer(Modifier.height(SettingsGrid.sectionGap)) }
            }
        }
        // The soft scroll edge under the field, as in the model sheet.
        val edge = Theme.Surface.grouped
        Box(
            Modifier.align(Alignment.BottomCenter).fillMaxWidth().height(105.dp)
                .background(Brush.verticalGradient(listOf(edge.copy(alpha = 0f), edge.copy(alpha = 0.9f)))),
        )
        SearchField(
            query, { query = it }, "Search models",
            Modifier.align(Alignment.BottomCenter).padding(horizontal = 28.dp).padding(bottom = searchBottom),
            height = 48.dp,
        )
        NavBar(
            title = { NavTitle(kind.pageTitle) },
            modifier = Modifier.consumeWindowInsets(WindowInsets.statusBars),
            scrollEdge = Theme.Surface.grouped,
            inSheet = true,
            leading = { NavCircleButton("chevron.left", "Back") { nav?.pop() } },
        )
    }
}

@Composable
private fun ChoiceRow(title: String, detail: String?, chosen: Boolean, separator: Boolean, onClick: () -> Unit) {
    IosRow(onClick = onClick, separator = separator) {
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            T(title, IosFont.body, Theme.Text.primary, maxLines = 2)
            if (detail != null) T(detail, IosFont.caption, Theme.Text.secondary, maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
        }
        Spacer(Modifier.width(SettingsGrid.checkGapX))
        Sym("checkmark", IosFont.body.semibold, Theme.accent, Modifier.alpha(if (chosen) 1f else 0f))
    }
}
