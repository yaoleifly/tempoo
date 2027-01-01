// Settings → Shared web pages: the cards published from the paired computer,
// each opening its share dialog, and the server they go to under a fold.

package me.yetone.alma.settings

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch
import me.yetone.alma.agents.AdvancedSection
import me.yetone.alma.app.AppModel
import me.yetone.alma.chat.CardShareConfig
import me.yetone.alma.chat.CardShareInfo
import me.yetone.alma.chat.CardShareStore
import me.yetone.alma.chat.WidgetShareManageDialog
import me.yetone.alma.chat.formatShareExpiry
import me.yetone.alma.chat.formatViewCount
import me.yetone.alma.design.AlertButton
import me.yetone.alma.design.IosConfirmationDialog
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosRow
import me.yetone.alma.design.IosSection
import me.yetone.alma.design.LocalSectionFill
import me.yetone.alma.design.NavCircleButton
import me.yetone.alma.design.SettingsGrid
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.SpinnerSize
import me.yetone.alma.design.SwipeAction
import me.yetone.alma.design.SwipeRow
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.L10n

@Composable
internal fun SharedWebPagesSettings(app: AppModel) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val computer = app.pairing?.id
    val backend = app.backend(null) ?: app.api?.backend

    val shares = CardShareStore.sharesFor(computer)
    val cachedConfig = CardShareStore.configFor(computer)

    var loading by remember(computer) { mutableStateOf(!CardShareStore.isLoaded(computer)) }
    var refreshing by remember { mutableStateOf(false) }
    var sharesError by remember { mutableStateOf<String?>(null) }

    var config by remember(computer) { mutableStateOf(cachedConfig ?: CardShareConfig()) }
    var urlDraft by remember(computer) { mutableStateOf(cachedConfig?.shareServerUrl.orEmpty()) }
    var tokenDraft by remember(computer) { mutableStateOf("") }
    var savingConfig by remember { mutableStateOf(false) }
    var configError by remember { mutableStateOf<String?>(null) }

    var confirmingStop by remember { mutableStateOf<CardShareInfo?>(null) }
    var managing by remember { mutableStateOf<String?>(null) }
    var showsServer by remember { mutableStateOf(false) }

    suspend fun refreshAll(syncUrlDraft: Boolean = false) {
        val b = backend
        if (b == null) {
            loading = false
            sharesError = "Not connected"
            return
        }
        refreshing = true
        try {
            coroutineScope {
                val sharesJob = async { CardShareStore.refresh(b, computer) }
                val cfgJob = async { CardShareStore.loadConfig(b, computer) }
                val sharesOk = sharesJob.await()
                val cfgResult = cfgJob.await()
                sharesError = if (sharesOk) null else "Couldn't load shared web pages"
                cfgResult.onSuccess { loadedCfg ->
                    val prevUrl = config.shareServerUrl
                    config = loadedCfg
                    if (syncUrlDraft || urlDraft == prevUrl) {
                        urlDraft = loadedCfg.shareServerUrl
                    }
                    configError = null
                }.onFailure { err ->
                    configError = ErrorText.of(err, "Failed")
                }
            }
        } finally {
            loading = false
            refreshing = false
        }
    }

    LaunchedEffect(backend, computer) {
        refreshAll(syncUrlDraft = true)
    }

    fun saveServerConfig() {
        val b = backend ?: run { configError = "Not connected"; return }
        if (savingConfig) return
        val nextUrl = urlDraft.trim()
        val nextToken = tokenDraft.trim()
        savingConfig = true
        configError = null
        scope.launch {
            val res = CardShareStore.saveConfig(
                backend = b,
                computer = computer,
                shareServerUrl = if (nextUrl != config.shareServerUrl) nextUrl else null,
                shareToken = nextToken.takeIf { it.isNotEmpty() },
                clearToken = false,
            )
            res.onSuccess { updated ->
                config = updated
                urlDraft = updated.shareServerUrl
                tokenDraft = ""
                Haptics.notify(Haptics.Notify.Success)
            }.onFailure { err ->
                configError = ErrorText.of(err, "Failed")
                Haptics.notify(Haptics.Notify.Error)
            }
            savingConfig = false
        }
    }

    fun resetServer() {
        val b = backend ?: run { configError = "Not connected"; return }
        if (savingConfig) return
        savingConfig = true
        configError = null
        scope.launch {
            val res = CardShareStore.saveConfig(
                backend = b,
                computer = computer,
                shareServerUrl = "",
                clearToken = config.hasToken,
            )
            res.onSuccess { updated ->
                config = updated
                urlDraft = updated.shareServerUrl
                tokenDraft = ""
                Haptics.notify(Haptics.Notify.Success)
            }.onFailure { err ->
                configError = ErrorText.of(err, "Failed")
                Haptics.notify(Haptics.Notify.Error)
            }
            savingConfig = false
        }
    }

    SettingsListScaffold(
        title = "Shared web pages",
        trailing = {
            NavCircleButton(
                "arrow.clockwise",
                L10n.tr("Refresh"),
                enabled = !refreshing && backend != null,
            ) {
                scope.launch { refreshAll() }
            }
        },
        onRefresh = { refreshAll() },
    ) {
        item(key = "shares-section") {
            IosSection {
                when {
                    loading && shares.isEmpty() -> Box(
                        Modifier.fillMaxWidth().padding(24.dp),
                        contentAlignment = Alignment.Center,
                    ) { Spinner() }
                    shares.isNotEmpty() -> shares.forEachIndexed { index, share ->
                        SwipeRow(
                            trailing = listOf(
                                SwipeAction("Stop sharing", "trash", Sys.red, stays = true) { confirmingStop = share },
                            ),
                            always = true,
                        ) {
                            SharedPageRow(
                                share,
                                busy = CardShareStore.isBusy(computer, share.sourceKey),
                                error = CardShareStore.errorFor(computer, share.sourceKey),
                                separator = index < shares.lastIndex || sharesError != null,
                            ) { managing = share.sourceKey }
                        }
                    }
                    sharesError == null -> IosRow(separator = false) {
                        Column(verticalArrangement = Arrangement.spacedBy(SettingsGrid.subtitleGapY)) {
                            T("No shared web pages yet", IosFont.body, Theme.Text.primary)
                            T("Share an interactive card from a chat to publish it as a web link.", IosFont.footnote, Sys.secondaryLabel)
                        }
                    }
                }
                sharesError?.let { IosRow(separator = false) { T(it, IosFont.body, Theme.Text.destructive) } }
            }
        }

        item(key = "config-section") {
            val dirty = urlDraft.trim() != config.shareServerUrl || tokenDraft.isNotBlank()
            val canReset = !dirty && (config.shareServerUrl.isNotEmpty() || config.hasToken)
            val live = !savingConfig && backend != null
            AdvancedSection(showsServer, { showsServer = !showsServer }, "Share server") {
                SettingsField(urlDraft, { urlDraft = it }, config.defaultShareServerUrl, url = true, onDone = { if (dirty) saveServerConfig() })
                SettingsField(
                    tokenDraft, { tokenDraft = it },
                    if (config.hasToken) "••••••••" else "API token (optional)",
                    secure = true,
                    separator = dirty || canReset || configError != null,
                    onDone = { if (dirty) saveServerConfig() },
                )
                if (dirty) {
                    IosRow(onClick = if (live) ::saveServerConfig else null, separator = configError != null) {
                        T("Save", IosFont.body, if (live) Theme.accent else Sys.tertiaryLabel, Modifier.weight(1f), maxLines = 1)
                        if (savingConfig) Spinner(SpinnerSize.mini)
                    }
                } else if (canReset) {
                    IosRow(onClick = if (live) ::resetServer else null, separator = configError != null) {
                        T("Reset to default", IosFont.body, if (live) Sys.red else Sys.tertiaryLabel, Modifier.weight(1f), maxLines = 1)
                        if (savingConfig) Spinner(SpinnerSize.mini)
                    }
                }
                configError?.let { IosRow(separator = false) { T(it, IosFont.body, Theme.Text.destructive) } }
            }
        }
    }

    managing?.let { key ->
        val share = CardShareStore.shareFor(computer, key)
        if (share == null) {
            LaunchedEffect(key) { managing = null }
        } else {
            WidgetShareManageDialog(
                title = share.title.ifBlank { L10n.tr("Interactive card") },
                sourceKey = key,
                share = share,
                hasUpdate = share.hasLocalUpdate(),
                isBusy = CardShareStore.isBusy(computer, key),
                error = CardShareStore.errorFor(computer, key),
                backend = backend,
                computer = computer,
                onCopy = { url ->
                    val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
                    cm?.setPrimaryClip(ClipData.newPlainText("Alma Card URL", url))
                    Haptics.notify(Haptics.Notify.Success)
                },
                onSystemShare = { url ->
                    managing = null
                    val send = Intent(Intent.ACTION_SEND).apply {
                        type = "text/plain"
                        putExtra(Intent.EXTRA_SUBJECT, share.title)
                        putExtra(Intent.EXTRA_TEXT, url)
                    }
                    runCatching { context.startActivity(Intent.createChooser(send, share.title).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
                },
                onOpenUrl = { url ->
                    runCatching { context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
                },
                onRepublish = null,
                onDismiss = { managing = null },
            )
        }
    }

    confirmingStop?.let { target ->
        val displayTitle = target.title.ifBlank { L10n.tr("Interactive card") }
        IosConfirmationDialog(
            title = "Stop sharing “$displayTitle”?",
            message = "Anyone with the link will no longer be able to view this page.",
            buttons = listOf(
                AlertButton("Stop sharing", AlertButton.Role.Destructive) {
                    confirmingStop = null
                    val b = backend ?: return@AlertButton
                    scope.launch {
                        val ok = CardShareStore.unshare(b, target.sourceKey, target.slug, computer)
                        if (ok) Haptics.impact() else Haptics.notify(Haptics.Notify.Error)
                    }
                },
                AlertButton("Cancel", AlertButton.Role.Cancel),
            ),
            onDismiss = { confirmingStop = null },
        )
    }
}

/** The page's name over one quiet line; the dialog it opens has the rest. */
@Composable
private fun SharedPageRow(share: CardShareInfo, busy: Boolean, error: String?, separator: Boolean, onClick: () -> Unit) {
    val about = listOfNotNull(
        formatViewCount(share.viewCount),
        if (share.expiresAt.isBlank()) null else remember(share.expiresAt) { formatShareExpiry(share.expiresAt) }.text,
        if (share.isPasscodeProtected) "Passcode" else null,
        if (share.hasLocalUpdate()) "Update available" else null,
    )
    IosRow(
        Modifier.background(LocalSectionFill.current ?: Theme.Surface.cell),
        onClick = onClick,
        separator = separator,
    ) {
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(SettingsGrid.subtitleGapY)) {
            T(
                share.title.ifBlank { "Interactive card" },
                IosFont.body,
                Theme.Text.primary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            T(about.joinToString(" · ") { L10n.tr(it) }, IosFont.footnote, Sys.secondaryLabel)
            if (!error.isNullOrEmpty()) T(error, IosFont.footnote, Theme.Text.destructive)
        }
        Spacer(Modifier.width(SettingsGrid.accessoryGapX))
        if (busy) Spinner(SpinnerSize.mini)
        else Sym("chevron.right", IosFont.footnote.copy(fontWeight = FontWeight.SemiBold), Sys.tertiaryLabel)
    }
}
