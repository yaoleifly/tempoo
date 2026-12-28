// Generative-UI widgets (the widgetRenderer tool and `alma send widget`):
// flowcharts, charts, reports, screenshot showcases, and small interactive
// pages. Every finished card is wrapped in an Artifact Card container with a
// compact header bar (title, full-screen expand button, and one-click web
// share button backed by share.alma.now / self-hosted share-server). Companion
// local assets are transparently fetched over the active LAN/Relay backend via
// `shouldInterceptRequest`. Port of Chat/WidgetView.swift.

package me.yetone.alma.chat

import android.annotation.SuppressLint
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.graphics.Color as AColor
import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.view.View
import android.view.ViewGroup
import android.webkit.JavascriptInterface
import android.webkit.RenderProcessGoneDetail
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import java.io.ByteArrayInputStream
import java.net.URLEncoder
import kotlin.math.abs
import kotlin.math.ceil
import kotlin.math.max
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.DialogBarGlyphs
import me.yetone.alma.design.FullRateWindow
import me.yetone.alma.design.Hairline
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.networking.Backend
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.sharedStateMapOf

/** A finished widgetRenderer call with markup to show. */
val Part.widgetHTML: String?
    get() {
        if (!isTool || toolName != "widgetRenderer" || state == "input-streaming") return null
        val html = input["html"]?.string
        return if (html.isNullOrEmpty()) null else html
    }

val Part.widgetTitle: String get() = input["title"]?.string ?: ""
val Part.widgetDescription: String get() = input["description"]?.string ?: ""
val Part.widgetCardID: String get() = input["cardId"]?.string ?: ""
val Part.widgetVersion: Int get() = input["version"]?.double?.toInt() ?: 0
val Part.widgetSeamless: Boolean get() = input["seamless"]?.bool == true

// MARK: - Share state store

data class CardShareInfo(
    val sourceKey: String,
    val cardId: String,
    val slug: String,
    val shareUrl: String,
    val title: String,
    val expiresAt: String,
    val updatedAt: String,
) {
    companion object {
        fun from(v: JsonValue?): CardShareInfo? {
            val sk = v?.get("sourceKey")?.string?.takeIf { it.isNotEmpty() } ?: return null
            val slug = v["slug"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            val url = v["shareUrl"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            return CardShareInfo(
                sourceKey = sk,
                cardId = v["cardId"]?.string ?: "",
                slug = slug,
                shareUrl = url,
                title = v["title"]?.string ?: "",
                expiresAt = v["expiresAt"]?.string ?: "",
                updatedAt = v["updatedAt"]?.string ?: "",
            )
        }
    }
}

object CardShareStore {
    val shares = sharedStateMapOf<String, CardShareInfo>()
    val busy = sharedStateMapOf<String, Boolean>()
    val errors = sharedStateMapOf<String, String>()
    private var loaded = false

    fun applyEvent(data: JsonValue) {
        val sk = data["sourceKey"]?.string?.takeIf { it.isNotEmpty() } ?: return
        if (data["revoked"]?.bool == true) {
            shares.remove(sk)
            return
        }
        CardShareInfo.from(data["share"])?.let { shares[sk] = it }
    }

    suspend fun loadIfNeeded(backend: Backend) {
        if (loaded) return
        loaded = true
        try {
            val r = backend.get("/api/cards/shares")
            if (r.isOK) {
                r.json?.get("shares")?.array?.forEach { item ->
                    CardShareInfo.from(item)?.let { shares[it.sourceKey] = it }
                }
            }
        } catch (_: Throwable) {
            loaded = false
        }
    }

    suspend fun share(
        backend: Backend,
        sourceKey: String,
        cardID: String,
        title: String,
        description: String,
        html: String,
        herdrPane: String,
        herdrPath: String,
        dark: Boolean,
        expiresInDays: Int = 0,
    ): CardShareInfo? {
        if (busy[sourceKey] == true) return shares[sourceKey]
        busy[sourceKey] = true
        errors.remove(sourceKey)
        return try {
            val pairs = mutableListOf<Pair<String, Any?>>(
                "sourceKey" to sourceKey,
                "dark" to dark,
                "expiresInDays" to expiresInDays,
            )
            if (cardID.isNotEmpty()) pairs.add("cardId" to cardID)
            if (title.isNotEmpty()) pairs.add("title" to title)
            if (description.isNotEmpty()) pairs.add("description" to description)
            if (html.isNotEmpty()) pairs.add("html" to html)
            if (herdrPane.isNotEmpty()) pairs.add("herdrPane" to herdrPane)
            if (herdrPath.isNotEmpty()) pairs.add("herdrPath" to herdrPath)
            val r = backend.post("/api/cards/share", JsonValue.of(*pairs.toTypedArray()))
            val info = if (r.isOK) CardShareInfo.from(r.json) else null
            if (info != null) {
                shares[sourceKey] = info
                info
            } else {
                errors[sourceKey] = r.json?.get("error")?.string ?: "Share failed (${r.status})"
                null
            }
        } catch (t: Throwable) {
            errors[sourceKey] = t.message ?: "Share failed"
            null
        } finally {
            busy.remove(sourceKey)
        }
    }

    suspend fun updateExpiry(backend: Backend, sourceKey: String, slug: String, days: Int) {
        if (busy[sourceKey] == true) return
        busy[sourceKey] = true
        errors.remove(sourceKey)
        try {
            val body = JsonValue.of("sourceKey" to sourceKey, "slug" to slug, "expiresInDays" to days)
            val r = backend.request("PATCH", "/api/cards/share", mapOf("content-type" to "application/json"), body.encoded())
            val info = if (r.isOK) CardShareInfo.from(r.json) else null
            if (info != null) shares[sourceKey] = info
            else errors[sourceKey] = r.json?.get("error")?.string ?: "Failed to update expiry"
        } catch (t: Throwable) {
            errors[sourceKey] = t.message ?: "Failed to update expiry"
        } finally {
            busy.remove(sourceKey)
        }
    }

    suspend fun unshare(backend: Backend, sourceKey: String, slug: String) {
        if (busy[sourceKey] == true) return
        busy[sourceKey] = true
        errors.remove(sourceKey)
        try {
            val q = "sourceKey=${URLEncoder.encode(sourceKey, "UTF-8")}&slug=${URLEncoder.encode(slug, "UTF-8")}"
            val r = backend.delete("/api/cards/share?$q")
            if (r.isOK) shares.remove(sourceKey)
            else errors[sourceKey] = r.json?.get("error")?.string ?: "Failed to stop sharing"
        } catch (t: Throwable) {
            errors[sourceKey] = t.message ?: "Failed to stop sharing"
        } finally {
            busy.remove(sourceKey)
        }
    }
}

private const val CARD_ASSET_HOST = "alma-card.local"

object WidgetAssetRewrite {
    private val assetRe = Regex("""\./assets/([a-zA-Z0-9._-]+)""")
    private val attrRe = Regex("""(?i)\b(src|poster)\s*=\s*(?:"([^"]*)"|'([^']*)')""")

    fun cardAssets(html: String, cardID: String): String {
        if (cardID.isEmpty() || !html.contains("./assets/")) return html
        val encID = URLEncoder.encode(cardID, "UTF-8").replace("+", "%20")
        return assetRe.replace(html) { m ->
            val name = URLEncoder.encode(m.groupValues[1], "UTF-8").replace("+", "%20")
            "https://$CARD_ASSET_HOST/api/cards/$encID/assets/$name"
        }
    }

    fun herdrAssets(html: String, pane: String, htmlPath: String): String {
        if (pane.isEmpty() || htmlPath.isEmpty()) return html
        val slash = htmlPath.lastIndexOf('/')
        val dir = if (slash > 0) htmlPath.substring(0, slash) else ""
        return attrRe.replace(html) { m ->
            val attr = m.groupValues[1]
            val dbl = m.groups[2]?.value
            val quote = if (dbl != null) "\"" else "'"
            val raw = (dbl ?: m.groupValues[3]).trim()
            val lv = raw.lowercase()
            if (raw.isEmpty() || raw.startsWith("#") || raw.startsWith("//") ||
                lv.startsWith("http://") || lv.startsWith("https://") ||
                lv.startsWith("data:") || lv.startsWith("blob:") ||
                raw.startsWith("/api/")
            ) return@replace m.value
            var ref = if (lv.startsWith("file://")) runCatching { Uri.parse(raw).path ?: raw }.getOrDefault(raw) else raw
            if (!ref.startsWith("/") && dir.isNotEmpty()) ref = "$dir/$ref"
            val qp = "pane=${URLEncoder.encode(pane, "UTF-8")}&path=${URLEncoder.encode(htmlPath, "UTF-8")}&ref=${URLEncoder.encode(ref, "UTF-8")}"
            "$attr=${quote}https://$CARD_ASSET_HOST/api/cards/herdr/asset?$qp$quote"
        }
    }
}

private object WidgetDocumentCache {
    val documents = HashMap<String, String>()
    /** Last measured height, so a row scrolled back into view keeps its size. */
    val heights = HashMap<String, Float>()
    /** Keys the backend could not render (an older Mac without the endpoint). */
    val unsupported = HashSet<String>()
    /** How many times a widget's renderer died while it was shown (see [WidgetWebView]). */
    val crashes = HashMap<String, Int>()

    const val MAX_CRASHES = 2
    const val MAX_HEIGHT = 4000f

    fun key(html: String, cardID: String, dark: Boolean): String = "${if (dark) "d" else "l"}|$cardID|${html.hashCode()}"
}

@Composable
fun WidgetView(
    part: Part?,
    html: String,
    titleOverride: String? = null,
    descriptionOverride: String? = null,
    sourceKeyOverride: String? = null,
    herdrPane: String = "",
    herdrPath: String = "",
    computer: String? = null,
    onPrompt: ((String) -> Unit)? = null,
    fallback: @Composable () -> Unit = { if (part != null) ToolGroupRow(listOf(part)) },
) {
    val app = LocalApp.current
    val thread = LocalThread.current
    val dark = LocalDark.current
    val scope = rememberCoroutineScope()
    val context = androidx.compose.ui.platform.LocalContext.current

    val cardID = part?.widgetCardID ?: ""
    val version = part?.widgetVersion ?: 0
    val seamless = part?.widgetSeamless == true
    val title = remember(titleOverride, part) {
        (titleOverride ?: part?.widgetTitle ?: "").trim().ifEmpty { "Interactive Card" }
    }
    val subtitle = remember(descriptionOverride, part) {
        (descriptionOverride ?: part?.widgetDescription ?: "").trim()
    }
    val sourceKey = remember(sourceKeyOverride, cardID, herdrPane, herdrPath, part, html) {
        when {
            !sourceKeyOverride.isNullOrEmpty() -> sourceKeyOverride
            cardID.isNotEmpty() -> "card:$cardID"
            herdrPane.isNotEmpty() && herdrPath.isNotEmpty() -> "herdr:$herdrPane:$herdrPath"
            !part?.toolCallId.isNullOrEmpty() -> "widget:${part!!.toolCallId}"
            else -> "widget:${html.hashCode()}"
        }
    }
    val resolvedHTML = remember(html, cardID, herdrPane, herdrPath) {
        when {
            cardID.isNotEmpty() -> WidgetAssetRewrite.cardAssets(html, cardID)
            herdrPane.isNotEmpty() && herdrPath.isNotEmpty() -> WidgetAssetRewrite.herdrAssets(html, herdrPane, herdrPath)
            else -> html
        }
    }
    val key = WidgetDocumentCache.key(resolvedHTML, cardID, dark)
    val backend = if (computer != null) app?.backend(computer) ?: app?.api?.backend else app?.api?.backend

    var document by remember(key) { mutableStateOf<String?>(null) }
    var unsupported by remember(key) { mutableStateOf(false) }
    var showFullScreen by remember { mutableStateOf(false) }
    var showShareDialog by remember { mutableStateOf(false) }

    val share = CardShareStore.shares[sourceKey]
    val isBusy = CardShareStore.busy[sourceKey] == true

    fun copyToClipboard(text: String) {
        val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
        cm?.setPrimaryClip(ClipData.newPlainText("Alma Card URL", text))
    }

    fun launchSystemShare(url: String) {
        val send = Intent(Intent.ACTION_SEND).apply {
            type = "text/plain"
            putExtra(Intent.EXTRA_SUBJECT, title)
            putExtra(Intent.EXTRA_TEXT, url)
        }
        runCatching {
            context.startActivity(Intent.createChooser(send, title).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        }
    }

    fun publish(openSystemShare: Boolean) {
        val b = backend ?: return
        scope.launch {
            val info = CardShareStore.share(b, sourceKey, cardID, title, subtitle, html, herdrPane, herdrPath, dark)
            if (info != null) {
                copyToClipboard(info.shareUrl)
                Haptics.notify(Haptics.Notify.Success)
                if (openSystemShare) launchSystemShare(info.shareUrl)
            } else {
                Haptics.notify(Haptics.Notify.Error)
                showShareDialog = true
            }
        }
    }

    fun handle(message: JsonValue) {
        when (message["type"]?.string) {
            "open-link" -> {
                val s = message["url"]?.string ?: return
                val uri = runCatching { Uri.parse(s) }.getOrNull() ?: return
                if ((uri.scheme?.lowercase() ?: "") !in listOf("http", "https")) return
                runCatching { context.startActivity(Intent(Intent.ACTION_VIEW, uri).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
            }
            "send-prompt" -> {
                val text = message["text"]?.string
                if (text.isNullOrEmpty()) return
                if (onPrompt != null) {
                    Haptics.impact(Haptics.Impact.Light)
                    onPrompt(text)
                    return
                }
                if (thread == null) return
                Haptics.impact(Haptics.Impact.Light)
                scope.launch { thread.send(text, emptyList()) }
            }
            else -> {}
        }
    }

    val doc = document
    when {
        unsupported -> fallback()
        seamless -> {
            if (doc != null) WidgetFrame(key, doc, backend, { handle(it) }, fallback)
            else WidgetPlaceholder()
        }
        else -> {
            val shape = RoundedCornerShape(14.dp)
            Column(
                Modifier
                    .fillMaxWidth()
                    .clip(shape)
                    .background(Theme.Surface.card)
                    .border(1.dp, Theme.Surface.separator, shape),
            ) {
                // ── Compact Card Header Bar ─────────────────────────
                Row(
                    Modifier
                        .fillMaxWidth()
                        .height(40.dp)
                        .background(Theme.Surface.code.copy(alpha = 0.55f))
                        .padding(start = 14.dp, end = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Row(
                        Modifier.weight(1f),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        T(
                            title,
                            IosFont.footnote.copy(fontWeight = FontWeight.SemiBold),
                            Theme.Text.primary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.weight(1f, fill = false),
                        )
                        if (version > 1) {
                            Box(
                                Modifier
                                    .clip(RoundedCornerShape(999.dp))
                                    .background(Theme.Surface.code)
                                    .padding(horizontal = 6.dp, vertical = 2.dp),
                            ) {
                                T("v$version", IosFont.caption2, Theme.Text.secondary, maxLines = 1)
                            }
                        }
                        if (share != null) {
                            val green = Color(0xFF10B981)
                            Row(
                                Modifier
                                    .clip(RoundedCornerShape(999.dp))
                                    .background(green.copy(alpha = 0.14f))
                                    .clickable {
                                        Haptics.selection()
                                        showShareDialog = true
                                    }
                                    .padding(horizontal = 7.dp, vertical = 2.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(4.dp),
                            ) {
                                Box(Modifier.size(6.dp).clip(CircleShape).background(green))
                                T("Shared", IosFont.caption2.copy(fontWeight = FontWeight.Medium), green, maxLines = 1)
                            }
                        }
                    }
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        Box(
                            Modifier
                                .size(32.dp)
                                .clip(RoundedCornerShape(8.dp))
                                .semantics { contentDescription = "Open card full screen" }
                                .clickable(enabled = doc != null) {
                                    Haptics.selection()
                                    showFullScreen = true
                                },
                            contentAlignment = Alignment.Center,
                        ) {
                            Sym("arrow.up.right", 15.dp, Theme.Text.secondary)
                        }
                        Box(
                            Modifier
                                .size(32.dp)
                                .clip(RoundedCornerShape(8.dp))
                                .semantics { contentDescription = if (share != null) "Manage shared link" else "Share as web page" }
                                .clickable(enabled = !isBusy && backend != null) {
                                    Haptics.impact(Haptics.Impact.Light)
                                    if (share != null) showShareDialog = true
                                    else publish(openSystemShare = true)
                                },
                            contentAlignment = Alignment.Center,
                        ) {
                            if (isBusy) Spinner()
                            else Sym("square.and.arrow.up", 15.dp, if (share != null) Theme.accent else Theme.Text.secondary)
                        }
                    }
                }
                Hairline()
                if (subtitle.isNotEmpty()) {
                    T(
                        subtitle,
                        IosFont.footnote,
                        Theme.Text.secondary,
                        modifier = Modifier.padding(start = 14.dp, end = 14.dp, top = 8.dp),
                    )
                }
                Box(Modifier.fillMaxWidth().padding(8.dp)) {
                    if (doc != null) WidgetFrame(key, doc, backend, { handle(it) }, fallback)
                    else WidgetPlaceholder()
                }
            }
        }
    }

    if (showFullScreen && doc != null) {
        Dialog(
            onDismissRequest = { showFullScreen = false },
            properties = DialogProperties(usePlatformDefaultWidth = false),
        ) {
            DialogBarGlyphs(dark)
            Column(Modifier.fillMaxSize().background(Theme.Surface.background)) {
                Row(
                    Modifier
                        .fillMaxWidth()
                        .height(52.dp)
                        .background(Theme.Surface.card)
                        .padding(horizontal = 14.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    T(
                        "Done",
                        IosFont.body.copy(fontWeight = FontWeight.SemiBold),
                        Theme.accent,
                        modifier = Modifier.clickable { showFullScreen = false }.padding(vertical = 8.dp, horizontal = 4.dp),
                    )
                    T(
                        title,
                        IosFont.subheadline.copy(fontWeight = FontWeight.SemiBold),
                        Theme.Text.primary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f).padding(horizontal = 12.dp),
                    )
                    Box(
                        Modifier
                            .size(34.dp)
                            .clip(RoundedCornerShape(8.dp))
                            .clickable {
                                showFullScreen = false
                                if (share != null) showShareDialog = true
                                else publish(openSystemShare = true)
                            },
                        contentAlignment = Alignment.Center,
                    ) {
                        Sym("square.and.arrow.up", 16.dp, Theme.accent)
                    }
                }
                Hairline()
                FullScreenWidgetWebView(doc, backend, { handle(it) }, Modifier.fillMaxSize())
            }
        }
    }

    if (showShareDialog) {
        val err = CardShareStore.errors[sourceKey]
        Dialog(onDismissRequest = { showShareDialog = false }) {
            FullRateWindow()
            val shape = RoundedCornerShape(16.dp)
            Column(
                Modifier
                    .fillMaxWidth()
                    .clip(shape)
                    .background(Theme.Surface.card)
                    .border(1.dp, Theme.Surface.separator, shape)
                    .padding(18.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                T(title, IosFont.headline, Theme.Text.primary, maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (!err.isNullOrEmpty()) {
                    T(err, IosFont.footnote, Theme.Text.destructive)
                }
                if (share != null) {
                    Box(
                        Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(10.dp))
                            .background(Theme.Surface.code)
                            .padding(10.dp),
                    ) {
                        T(share.shareUrl, IosFont.caption.copy(fontFamily = FontFamily.Monospace), Theme.Text.primary, maxLines = 2)
                    }
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        ShareActionChip("doc.on.doc", "Copy") {
                            copyToClipboard(share.shareUrl)
                            Haptics.notify(Haptics.Notify.Success)
                        }
                        ShareActionChip("square.and.arrow.up", "Share") {
                            showShareDialog = false
                            launchSystemShare(share.shareUrl)
                        }
                        ShareActionChip("globe", "Open") {
                            runCatching {
                                context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(share.shareUrl)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                            }
                        }
                    }
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        ShareActionChip("arrow.clockwise", "Update") { publish(openSystemShare = false) }
                        for ((days, label) in listOf(0 to "Never", 7 to "7d", 30 to "30d")) {
                            ShareActionChip(null, label) {
                                val b = backend ?: return@ShareActionChip
                                scope.launch { CardShareStore.updateExpiry(b, sourceKey, share.slug, days) }
                            }
                        }
                    }
                    Row(
                        Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        ShareActionChip("trash", "Stop Sharing", destructive = true) {
                            val b = backend ?: return@ShareActionChip
                            scope.launch {
                                CardShareStore.unshare(b, sourceKey, share.slug)
                                if (CardShareStore.shares[sourceKey] == null) showShareDialog = false
                            }
                        }
                        T(
                            "Done",
                            IosFont.subheadline.copy(fontWeight = FontWeight.SemiBold),
                            Theme.accent,
                            modifier = Modifier.clickable { showShareDialog = false }.padding(8.dp),
                        )
                    }
                } else {
                    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                        T(
                            "Close",
                            IosFont.subheadline.copy(fontWeight = FontWeight.SemiBold),
                            Theme.accent,
                            modifier = Modifier.clickable { showShareDialog = false }.padding(8.dp),
                        )
                    }
                }
            }
        }
    }

    LaunchedEffect(key, backend) {
        if (backend != null) CardShareStore.loadIfNeeded(backend)
        val cache = WidgetDocumentCache
        if (key in cache.unsupported) { unsupported = true; return@LaunchedEffect }
        cache.documents[key]?.let { document = it; return@LaunchedEffect }
        val b = backend ?: return@LaunchedEffect
        val body = JsonValue.of("html" to resolvedHTML, "isDark" to dark)
        try {
            val r = b.post("/api/generative-ui/document", body)
            val d = if (r.isOK) r.json?.get("document")?.string else null
            if (d == null) {
                if (r.status == 404) { cache.unsupported.add(key); unsupported = true }
                return@LaunchedEffect
            }
            cache.documents[key] = d
            document = d
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (_: Throwable) {
            // Tunnel hiccup: leave the placeholder; the effect reruns when the row returns.
        }
    }
}

@Composable
private fun ShareActionChip(icon: String?, label: String, destructive: Boolean = false, onClick: () -> Unit) {
    val fg = if (destructive) Theme.Text.destructive else Theme.Text.primary
    val shape = RoundedCornerShape(8.dp)
    Row(
        Modifier
            .clip(shape)
            .border(1.dp, if (destructive) Theme.Text.destructive.copy(alpha = 0.35f) else Theme.Surface.separator, shape)
            .clickable(onClick = onClick)
            .padding(horizontal = 10.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        if (icon != null) Sym(icon, 13.dp, fg)
        T(label, IosFont.caption.copy(fontWeight = FontWeight.Medium), fg, maxLines = 1)
    }
}

@Composable
private fun WidgetFrame(
    key: String,
    document: String,
    backend: Backend?,
    onMessage: (JsonValue) -> Unit,
    fallback: @Composable () -> Unit,
) {
    var height by remember(key) { mutableFloatStateOf(WidgetDocumentCache.heights[key] ?: 0f) }
    var crashes by remember(key) { mutableStateOf(WidgetDocumentCache.crashes[key] ?: 0) }
    if (crashes >= WidgetDocumentCache.MAX_CRASHES) {
        fallback()
        return
    }
    Box {
        WidgetWebView(
            "$key#$crashes",
            document,
            backend,
            onMessage = { m ->
                if (m["type"]?.string == "widget-resize") {
                    val h = m["height"]?.double
                    if (h != null && h > 0) {
                        val next = ceil(h).toFloat().coerceAtMost(WidgetDocumentCache.MAX_HEIGHT)
                        if (abs(next - height) >= 1) {
                            height = next
                            WidgetDocumentCache.heights[key] = next
                        }
                    }
                } else {
                    onMessage(m)
                }
            },
            onGone = {
                val n = (WidgetDocumentCache.crashes[key] ?: 0) + 1
                WidgetDocumentCache.crashes[key] = n
                crashes = n
            },
            Modifier.fillMaxWidth().height(max(height, 1f).dp).alpha(if (height > 0) 1f else 0f),
        )
        if (height == 0f) WidgetPlaceholder()
    }
}

@Composable
internal fun WidgetPlaceholder() {
    Box(
        Modifier.fillMaxWidth().height(120.dp).clip(RoundedCornerShape(10.dp)).background(Theme.Surface.code),
        contentAlignment = Alignment.Center,
    ) { Spinner() }
}

private const val widgetBridge = """
window.addEventListener('message', function (e) {
  var d = e.data;
  if (d && typeof d === 'object' && typeof d.type === 'string') {
    try { AlmaWidget.postMessage(JSON.stringify(d)); } catch (err) { /* handler gone during teardown */ }
  }
});
"""

private const val widgetTouch = """
(function () {
  var st = document.createElement('style');
  st.textContent = 'html{-webkit-tap-highlight-color:transparent}';
  (document.head || document.documentElement).appendChild(st);
  document.addEventListener('touchstart', function (e) {
    var el = e.target;
    while (el && el.nodeType === 1) {
      var tag = el.tagName;
      if (tag === 'CANVAS' || tag === 'SVG' || tag === 'INPUT' && el.type === 'range') {
        try { AlmaWidget.hold(); } catch (err) {}
        return;
      }
      el = el.parentElement;
    }
  }, { passive: true });
  function gate(rules, owner) {
    for (var i = rules.length - 1; i >= 0; i--) {
      var r = rules[i];
      if (r.type === 1 && r.selectorText && r.selectorText.indexOf(':hover') >= 0) {
        var sel = r.selectorText, body = r.cssText.slice(r.cssText.indexOf('{'));
        var parts = sel.indexOf('(') < 0 ? sel.split(',') : [sel];
        var hover = parts.filter(function (p) { return p.indexOf(':hover') >= 0; });
        var rest = parts.filter(function (p) { return p.indexOf(':hover') < 0; });
        try {
          owner.deleteRule(i);
          owner.insertRule('@media (hover: hover){' + hover.join(',') + body + '}', i);
          if (rest.length) owner.insertRule(rest.join(',') + body, i);
        } catch (e) {}
      } else if ((r.type === 4 && !/hover/.test(r.conditionText || (r.media && r.media.mediaText) || '')) || r.type === 12) {
        gate(r.cssRules, r);
      }
    }
  }
  function run() {
    for (var k = 0; k < document.styleSheets.length; k++) {
      try { gate(document.styleSheets[k].cssRules, document.styleSheets[k]); } catch (e) {}
    }
  }
  document.addEventListener('DOMContentLoaded', run);
  window.addEventListener('load', run);
})();
"""

private val headTagRe = Regex("<head[^>]*>", RegexOption.IGNORE_CASE)

private fun withBridge(document: String): String {
    val tag = "<script>$widgetBridge</script><script>$widgetTouch</script>"
    val head = headTagRe.find(document)
    return if (head != null) document.substring(0, head.range.last + 1) + tag + document.substring(head.range.last + 1) else tag + document
}

private fun interceptCardAsset(request: WebResourceRequest, backend: Backend?): WebResourceResponse? {
    val url = request.url ?: return null
    if (url.host != CARD_ASSET_HOST || backend == null) return null
    val path = (url.encodedPath ?: return null) + (url.encodedQuery?.let { "?$it" } ?: "")
    return runCatching {
        val resp = runBlocking { backend.get(path) }
        if (!resp.isOK) return@runCatching null
        val mime = resp.headers["content-type"]?.substringBefore(';')?.trim() ?: "application/octet-stream"
        WebResourceResponse(mime, null, ByteArrayInputStream(resp.body))
    }.getOrNull()
}

private object WidgetWebViews {
    private const val MAX = 6
    private val views = object : LinkedHashMap<String, StaticWebView>(8, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<String, StaticWebView>): Boolean {
            if (size <= MAX) return false
            if (!eldest.value.isAttachedToWindow) release(eldest.value)
            return true
        }
    }

    fun take(key: String): StaticWebView? =
        views[key]?.takeIf { !it.isAttachedToWindow }?.also { (it.parent as? ViewGroup)?.removeView(it) }
    fun put(key: String, web: StaticWebView) { views[key] = web }
    fun forget(web: StaticWebView) {
        views.entries.filter { it.value === web }.map { it.key }.forEach { views.remove(it) }
        if (!web.isAttachedToWindow) release(web)
    }
    fun owns(web: StaticWebView): Boolean = views.containsValue(web)
    fun release(web: StaticWebView) { web.removeJavascriptInterface("AlmaWidget"); web.destroy() }
}

private class StaticWebView(context: Context) : WebView(context) {
    var loaded: String? = null
    var backend: Backend? = null
    var onMessage: (JsonValue) -> Unit = {}
    var onGone: () -> Unit = {}
    var touching = false

    override fun dispatchTouchEvent(event: android.view.MotionEvent): Boolean {
        when (event.actionMasked) {
            android.view.MotionEvent.ACTION_DOWN -> touching = true
            android.view.MotionEvent.ACTION_UP, android.view.MotionEvent.ACTION_CANCEL -> touching = false
        }
        return super.dispatchTouchEvent(event)
    }

    override fun overScrollBy(deltaX: Int, deltaY: Int, scrollX: Int, scrollY: Int, scrollRangeX: Int, scrollRangeY: Int, maxOverScrollX: Int, maxOverScrollY: Int, isTouchEvent: Boolean) = false
    override fun scrollTo(x: Int, y: Int) {}
}

@SuppressLint("SetJavaScriptEnabled")
@Composable
private fun WidgetWebView(key: String, document: String, backend: Backend?, onMessage: (JsonValue) -> Unit, onGone: () -> Unit, modifier: Modifier) {
    AndroidView(
        factory = { ctx ->
            WidgetWebViews.take(key)?.also { it.onMessage = onMessage; it.onGone = onGone; it.backend = backend } ?: StaticWebView(ctx).apply {
                setBackgroundColor(AColor.TRANSPARENT)
                isVerticalScrollBarEnabled = false
                isHorizontalScrollBarEnabled = false
                overScrollMode = View.OVER_SCROLL_NEVER
                settings.javaScriptEnabled = true
                settings.domStorageEnabled = true
                settings.offscreenPreRaster = true
                this.backend = backend
                val main = Handler(Looper.getMainLooper())
                addJavascriptInterface(object {
                    @JavascriptInterface
                    fun hold() {
                        main.post { if (this@apply.touching) this@apply.parent?.requestDisallowInterceptTouchEvent(true) }
                    }

                    @JavascriptInterface
                    fun postMessage(json: String) {
                        val body = JsonValue.parse(json) ?: return
                        if (body !is JsonValue.Obj) return
                        main.post { this@apply.onMessage(body) }
                    }
                }, "AlmaWidget")
                webViewClient = object : WebViewClient() {
                    override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse? =
                        interceptCardAsset(request, this@apply.backend) ?: super.shouldInterceptRequest(view, request)

                    override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                        if (!request.isForMainFrame) return false
                        val url = request.url
                        if ((url.scheme?.lowercase() ?: "") in listOf("http", "https") && url.host != CARD_ASSET_HOST) {
                            runCatching { view.context.startActivity(Intent(Intent.ACTION_VIEW, url).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
                        }
                        return true
                    }

                    override fun onRenderProcessGone(view: WebView, detail: RenderProcessGoneDetail): Boolean {
                        val gone = this@apply.onGone
                        WidgetWebViews.forget(this@apply)
                        gone()
                        return true
                    }
                }
                this.onMessage = onMessage
                this.onGone = onGone
                loadDataWithBaseURL("https://$CARD_ASSET_HOST/", withBridge(document), "text/html", "utf-8", null)
                loaded = document
            }.also { WidgetWebViews.put(key, it) }
        },
        update = { web ->
            web.onMessage = onMessage
            web.onGone = onGone
            web.backend = backend
            if (web.loaded != document) {
                web.loaded = document
                web.loadDataWithBaseURL("https://$CARD_ASSET_HOST/", withBridge(document), "text/html", "utf-8", null)
            }
        },
        onRelease = { web -> if (!WidgetWebViews.owns(web)) WidgetWebViews.release(web) },
        modifier = modifier,
    )
}

@SuppressLint("SetJavaScriptEnabled")
@Composable
private fun FullScreenWidgetWebView(document: String, backend: Backend?, onMessage: (JsonValue) -> Unit, modifier: Modifier) {
    AndroidView(
        factory = { ctx ->
            WebView(ctx).apply {
                setBackgroundColor(AColor.TRANSPARENT)
                settings.javaScriptEnabled = true
                settings.domStorageEnabled = true
                settings.builtInZoomControls = true
                settings.displayZoomControls = false
                val main = Handler(Looper.getMainLooper())
                addJavascriptInterface(object {
                    @JavascriptInterface
                    fun hold() {}
                    @JavascriptInterface
                    fun postMessage(json: String) {
                        val body = JsonValue.parse(json) ?: return
                        if (body !is JsonValue.Obj) return
                        main.post { onMessage(body) }
                    }
                }, "AlmaWidget")
                webViewClient = object : WebViewClient() {
                    override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse? =
                        interceptCardAsset(request, backend) ?: super.shouldInterceptRequest(view, request)

                    override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                        if (!request.isForMainFrame) return false
                        val url = request.url
                        if ((url.scheme?.lowercase() ?: "") in listOf("http", "https") && url.host != CARD_ASSET_HOST) {
                            runCatching { view.context.startActivity(Intent(Intent.ACTION_VIEW, url).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
                        }
                        return true
                    }
                }
                loadDataWithBaseURL("https://$CARD_ASSET_HOST/", withBridge(document), "text/html", "utf-8", null)
            }
        },
        modifier = modifier,
    )
}
