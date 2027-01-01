// Settings → Voice Input: which engine turns speech into words for the
// microphone in the agent chat and the screen pages (ScreenDictation.kt).
// Mirrors iOS VoiceInputSettings.swift; iOS's "Apple" engine is the phone's
// own recognizer here, "System".

package me.yetone.alma.settings

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.unit.dp
import me.yetone.alma.app.AlmaApplication
import me.yetone.alma.artifacts.ComputerSpeech
import me.yetone.alma.artifacts.DoubaoKeys
import me.yetone.alma.artifacts.DoubaoPipe
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import me.yetone.alma.artifacts.ASRDownloads
import me.yetone.alma.artifacts.ASRModel
import me.yetone.alma.design.*
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.Haptics
import java.util.Locale
import me.yetone.alma.support.sharedStateOf

enum class DictationEngine(val raw: String) {
    Alma("alma"),
    System("system"),
    Streaming("streaming"),
    SenseVoice("senseVoice"),
    FireRed("fireRed"),
    Computer("computer"),
    Doubao("doubao");

    val title: String
        get() = when (this) {
            Alma -> "Alma"
            System -> "System"
            Streaming -> "Paraformer"
            SenseVoice -> "SenseVoice"
            FireRed -> "FireRedASR"
            Computer -> "Your computer"
            Doubao -> "Doubao"
        }

    val subtitle: String
        get() = when (this) {
            Alma -> "On this device. Words appear as you speak; SenseVoice re-reads them when you finish."
            System -> "Your phone's own recognizer, in its language. Nothing to set up."
            Streaming -> "On this device. Chinese and English, typed as you speak; punctuated at each pause."
            SenseVoice -> "On this device. Chinese, English, Japanese, Korean and Cantonese, mixed freely."
            FireRed -> "On this device. The most accurate for Mandarin; a large download, and slower."
            Computer -> "The speech service set in Alma on your computer. Words appear when you finish speaking."
            Doubao -> "Volcengine's cloud recognizer, the one in the Doubao keyboard. Uses your own keys."
        }

    /** Uses the phone's recognizer (Alma's shows its words while talking). */
    val usesSystem: Boolean get() = this == System || this == Alma

    /** The models an on-device engine needs, downloaded from Settings. */
    val models: List<ASRModel>
        get() = when (this) {
            System, Computer, Doubao -> emptyList()
            Streaming -> listOf(ASRModel.paraformer, ASRModel.punctuation)
            Alma, SenseVoice -> listOf(ASRModel.senseVoice)
            FireRed -> listOf(ASRModel.fireRed, ASRModel.punctuation)
        }

    companion object {
        const val defaultsKey = "dictation.engine"

        // `@AppStorage`: the settings row and this page both redraw on a
        // change. Lazy, so the enum loads without Android (unit tests).
        private val stored by lazy {
            migrate()
            sharedStateOf(Defaults.string(defaultsKey))
        }

        var current: DictationEngine
            get() = entries.firstOrNull { it.raw == stored.value } ?: Alma
            set(value) {
                stored.value = value.raw
                Defaults.set(defaultsKey, value.raw)
            }

        /** System was the default before Alma's engine: a phone that has
         *  "system" stored moves to Alma's once (it shows the same words
         *  while talking, and falls back to System's without its model). */
        private fun migrate() {
            val key = "dictation.engine.alma-default"
            if (Defaults.bool(key)) return
            Defaults.set(key, true)
            if (Defaults.string(defaultsKey) == System.raw) Defaults.set(defaultsKey, Alma.raw)
        }
    }
}

/** Which service the computer uses, asked when the page opens. */
@Composable
private fun ComputerServiceSection() {
    var asking by remember { mutableStateOf(true) }
    var reached by remember { mutableStateOf(false) }
    var service by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(Unit) {
        val settings = try {
            AlmaApplication.app.api?.backend?.get("/api/settings")?.takeIf { it.isOK }?.json
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            null
        }
        reached = settings != null
        service = ComputerSpeech.service(settings)
        asking = false
    }
    IosSection(
        footer = if (!asking && reached && service == null) {
            "Choose a speech service in Alma on your computer: Settings → Voice → Speech input."
        } else null,
    ) {
        IosRow(separator = false) {
            T("Speech service", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
            if (asking) Spinner()
            else T(service ?: if (reached) "Not set up" else "Not connected", IosFont.body, Theme.Text.secondary, maxLines = 1)
        }
    }
}

@Composable
fun VoiceInputSettings() {
    val selected = DictationEngine.current
    var apiKey by remember { mutableStateOf(DoubaoKeys.apiKey()) }
    var appID by remember { mutableStateOf(DoubaoKeys.appID()) }
    var accessToken by remember { mutableStateOf(DoubaoKeys.accessToken()) }
    var resourceID by remember {
        mutableStateOf(DoubaoKeys.resourceID().let { if (it == DoubaoKeys.defaultResource) "" else it })
    }
    var removing by remember {
        mutableStateOf(if (me.yetone.alma.support.DevFlags.env("ALMA_DEV_CONFIRM") == "remove") selected.models.firstOrNull() else null)
    }
    val nav = LocalNav.current
    var testing by remember { mutableStateOf(false) }
    var testResult by remember { mutableStateOf<Result<String>?>(null) }
    val scope = rememberCoroutineScope()

    Box(Modifier.fillMaxSize().background(Theme.Surface.grouped)) {
        Column(
            Modifier.fillMaxSize().glassSource().verticalScroll(rememberScrollState())
                .padding(top = SettingsGrid.sheetTop + SettingsGrid.navBarH + SettingsGrid.pushedTop).iosBottomSafeArea(),
        ) {
            // A header-less first section sits lower on iOS (measured).
            IosSection {
                val engines = DictationEngine.entries
                engines.forEachIndexed { i, engine ->
                    IosRow(
                        onClick = {
                            Haptics.selection()
                            DictationEngine.current = engine
                            // Small enough to fetch on a tap; FireRedASR waits for its button.
                            if (engine != DictationEngine.FireRed) {
                                for (m in engine.models) if (ASRDownloads.status(m) == ASRDownloads.Status.Missing) ASRDownloads.start(m)
                            }
                        },
                        separator = i < engines.lastIndex,
                    ) {
                        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(SettingsGrid.subtitleGapY)) {
                            T(engine.title, IosFont.body, Theme.Text.primary)
                            T(engine.subtitle, IosFont.footnote, Theme.Text.secondary)
                        }
                        // HStack(spacing: 12) around Spacer(minLength: 8): 32pt before the check.
                        Spacer(Modifier.width(SettingsGrid.checkGapX))
                        Sym("checkmark", IosFont.body.semibold, Theme.accent, Modifier.alpha(if (engine == selected) 1f else 0f))
                    }
                }
            }

            for (m in selected.models) {
                IosSection(
                    header = m.title,
                    footer = if (m == selected.models.last()) "These models run entirely on this device; your voice never leaves it." else null,
                ) {
                    ModelRows(m) { removing = m }
                }
            }

            if (selected == DictationEngine.Computer) ComputerServiceSection()

            if (selected == DictationEngine.Doubao) {
                IosSection(
                    header = "Volcengine keys",
                    footer = "The new Doubao Speech console gives one API Key. The old console gives an App ID and Access Token instead.",
                ) {
                    FieldRow(apiKey, "API key", secure = true, separator = false) { apiKey = it; testResult = null; DoubaoKeys.setApiKey(it) }
                }
                IosSection(
                    footer = "From the Volcengine console → Doubao Speech → Streaming Speech Recognition (big model). " +
                        "Keys stay on this device, encrypted; audio goes to Volcengine while you dictate.",
                ) {
                    FieldRow(appID, "App ID") { appID = it; testResult = null; DoubaoKeys.setAppID(it) }
                    FieldRow(accessToken, "Access token", secure = true) { accessToken = it; testResult = null; DoubaoKeys.setAccessToken(it) }
                    FieldRow(
                        resourceID, DoubaoKeys.defaultResource,
                        style = IosFont.callout.monospaced, separator = false,
                    ) { resourceID = it; testResult = null; DoubaoKeys.setResourceID(it) }
                }
                IosSection {
                    val keys = DoubaoKeys.load()
                    ButtonRow(
                        if (testing) "Testing…" else "Test connection",
                        color = if (testing || keys == null) Sys.tertiaryLabel else Theme.accent,
                        separator = testResult != null,
                    ) {
                        if (testing || keys == null) return@ButtonRow
                        val typed = resourceID.isNotBlank()
                        testing = true
                        scope.launch {
                            val result = DoubaoPipe.test(keys, typed)
                            testing = false
                            // A blank Resource ID keeps the one the keys open.
                            result.getOrNull()?.let { r ->
                                if (!typed && r != DoubaoKeys.defaultResource) { resourceID = r; DoubaoKeys.setResourceID(r) }
                            }
                            testResult = result
                            Haptics.selection()
                        }
                    }
                    testResult?.let { r ->
                        IosRow(separator = false) {
                            val ok = r.getOrNull()
                            T(
                                if (ok != null) "Connected ($ok)" else (r.exceptionOrNull()?.message ?: "Doubao refused the connection."),
                                IosFont.footnote, if (ok != null) Theme.Text.secondary else Theme.Text.destructive,
                                Modifier.weight(1f),
                            )
                        }
                    }
                }
            }
        }
        NavBar(
            title = { NavTitle("Voice input") },
            modifier = Modifier.consumeWindowInsets(WindowInsets.statusBars),
            scrollEdge = Theme.Surface.grouped,
            inSheet = true,
            leading = { NavCircleButton("chevron.left", "Back") { nav?.pop() } },
        )
    }

    removing?.let { m ->
        IosConfirmationDialog(
            title = "Remove the ${m.title} model?",
            message = "Frees ${byteCount(m.downloadSize)}. Voice input switches back to System until you download it again.",
            buttons = listOf(
                AlertButton("Cancel", AlertButton.Role.Cancel),
                AlertButton("Remove", AlertButton.Role.Destructive) {
                    ASRDownloads.remove(m)
                    // Alma's engine keeps going on the phone's words alone.
                    val engine = DictationEngine.current
                    if (engine != DictationEngine.Alma && m in engine.models) DictationEngine.current = DictationEngine.System
                },
            ),
            onDismiss = { removing = null },
        )
    }
}

/** One model's download state, and what can be done about it. */
@Composable
private fun ModelRows(m: ASRModel, onRemove: () -> Unit) {
    when (val status = ASRDownloads.status(m)) {
        ASRDownloads.Status.Missing ->
            ButtonRow("Download (${byteCount(m.downloadSize)})", separator = false) { ASRDownloads.start(m) }
        is ASRDownloads.Status.Downloading -> {
            IosRow {
                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(SettingsGrid.stackGapY)) {
                    Row {
                        T("Downloading…", IosFont.body, Theme.Text.primary, Modifier.weight(1f))
                        T("${(status.fraction * 100).toInt()}%", IosFont.body, Theme.Text.secondary)
                    }
                    ProgressBar(status.fraction)
                }
            }
            ButtonRow("Cancel", separator = false) { ASRDownloads.cancel(m) }
        }
        ASRDownloads.Status.Ready -> {
            IosRow {
                T("Status", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                T("Ready", IosFont.body, Theme.Text.secondary, maxLines = 1)
            }
            ButtonRow("Remove model", color = Theme.Text.destructive, separator = false, onClick = onRemove)
        }
        is ASRDownloads.Status.Failed -> {
            IosRow { T(status.message, IosFont.footnote, Theme.Text.destructive, Modifier.weight(1f)) }
            ButtonRow("Try again", separator = false) { ASRDownloads.start(m) }
        }
    }
}

/** A `Button` row in a List: the title in the tint, leading. */
@Composable
private fun ButtonRow(title: String, color: androidx.compose.ui.graphics.Color = Theme.accent, separator: Boolean = true, onClick: () -> Unit) {
    IosRow(onClick = onClick, separator = separator) {
        T(title, IosFont.body, color, Modifier.weight(1f), maxLines = 1)
    }
}

/** A `TextField` row: the prompt in placeholder grey until typed over. */
@Composable
private fun FieldRow(
    value: String,
    prompt: String,
    secure: Boolean = false,
    style: TextStyle = IosFont.body,
    separator: Boolean = true,
    onChange: (String) -> Unit,
) {
    IosRow(separator = separator) {
        Box(Modifier.weight(1f)) {
            if (value.isEmpty()) T(prompt, style, Sys.tertiaryLabel, maxLines = 1)
            BasicTextField(
                value, onChange, Modifier.fillMaxWidth(),
                singleLine = true,
                textStyle = style.copy(color = Theme.Text.primary),
                cursorBrush = SolidColor(Theme.accent),
                visualTransformation = if (secure) PasswordVisualTransformation() else VisualTransformation.None,
                keyboardOptions = KeyboardOptions(
                    capitalization = KeyboardCapitalization.None,
                    autoCorrectEnabled = false,
                    keyboardType = if (secure) KeyboardType.Password else KeyboardType.Ascii,
                ),
            )
        }
    }
}

/** `ProgressView(value:)`: a 4pt capsule track, filled in the tint. */
@Composable
private fun ProgressBar(fraction: Double) {
    Box(Modifier.fillMaxWidth().height(SettingsGrid.progressH).clip(RoundedCornerShape(SettingsGrid.progressRadius)).background(Sys.gray5)) {
        Box(Modifier.fillMaxWidth(fraction.toFloat().coerceIn(0f, 1f)).fillMaxHeight().background(Theme.accent))
    }
}

/** `ByteCountFormatter(countStyle: .file)`: decimal megabytes, one place. */
private fun byteCount(bytes: Long): String = String.format(Locale.US, "%.1f MB", bytes / 1_000_000.0)
