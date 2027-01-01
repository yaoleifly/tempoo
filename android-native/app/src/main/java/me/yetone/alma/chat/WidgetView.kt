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
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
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
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import java.io.ByteArrayInputStream
import java.net.URLEncoder
import java.security.MessageDigest
import java.time.Duration
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle
import kotlin.math.abs
import kotlin.math.ceil
import kotlin.math.max
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.DialogBarGlyphs
import me.yetone.alma.design.FullRateWindow
import me.yetone.alma.design.Hairline
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.SpinnerSize
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.networking.Backend
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.Iso
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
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

internal fun sha256Hex(text: String): String {
    val digest = MessageDigest.getInstance("SHA-256").digest(text.toByteArray(Charsets.UTF_8))
    val out = StringBuilder(digest.size * 2)
    for (b in digest) {
        val v = b.toInt() and 0xff
        out.append("0123456789abcdef"[v ushr 4])
        out.append("0123456789abcdef"[v and 0x0f])
    }
    return out.toString()
}

data class ShareExpiryLabel(val text: String, val expired: Boolean)

internal fun formatViewCount(viewCount: Int): String {
    val n = viewCount.coerceAtLeast(0)
    return if (n == 1) "1 view" else "$n views"
}

internal fun formatShareExpiry(expiresAt: String, now: Instant = Instant.now()): ShareExpiryLabel {
    val raw = expiresAt.trim()
    if (raw.isEmpty()) return ShareExpiryLabel("Never expires", false)
    val instant = Iso.parse(raw) ?: return ShareExpiryLabel(raw, false)
    if (!instant.isAfter(now)) return ShareExpiryLabel("Expired", true)
    val secs = Duration.between(now, instant).seconds
    val days = (secs / 86_400L).toInt()
    val label = when {
        days < 1 -> "Expires today"
        days == 1 -> "Expires in 1 day"
        days <= 30 -> "Expires in $days days"
        else -> {
            val formatted = DateTimeFormatter.ofLocalizedDate(FormatStyle.MEDIUM)
                .withZone(ZoneId.systemDefault())
                .format(instant)
            "Expires $formatted"
        }
    }
    return ShareExpiryLabel(label, false)
}

internal fun buildShareCreatePayload(
    sourceKey: String,
    cardID: String,
    title: String,
    description: String,
    html: String,
    herdrPane: String,
    herdrPath: String,
    dark: Boolean,
    expiresInDays: Int? = null,
    passcode: String? = null,
): JsonValue {
    val pairs = mutableListOf<Pair<String, Any?>>(
        "sourceKey" to sourceKey,
        "dark" to dark,
    )
    if (cardID.isNotEmpty()) pairs.add("cardId" to cardID)
    if (title.isNotEmpty()) pairs.add("title" to title)
    if (description.isNotEmpty()) pairs.add("description" to description)
    if (html.isNotEmpty()) pairs.add("html" to html)
    if (herdrPane.isNotEmpty()) pairs.add("herdrPane" to herdrPane)
    if (herdrPath.isNotEmpty()) pairs.add("herdrPath" to herdrPath)
    if (expiresInDays != null) pairs.add("expiresInDays" to expiresInDays)
    if (passcode != null) pairs.add("passcode" to passcode)
    return JsonValue.of(*pairs.toTypedArray())
}

internal fun buildSharePatchPayload(
    sourceKey: String,
    slug: String,
    expiresInDays: Int? = null,
    passcode: String? = null,
): JsonValue {
    val pairs = mutableListOf<Pair<String, Any?>>(
        "sourceKey" to sourceKey,
        "slug" to slug,
    )
    if (expiresInDays != null) pairs.add("expiresInDays" to expiresInDays)
    if (passcode != null) pairs.add("passcode" to passcode)
    return JsonValue.of(*pairs.toTypedArray())
}

internal fun buildCardConfigPayload(
    shareServerUrl: String? = null,
    shareToken: String? = null,
    clearToken: Boolean = false,
): JsonValue {
    val pairs = mutableListOf<Pair<String, Any?>>()
    if (shareServerUrl != null) pairs.add("shareServerUrl" to shareServerUrl.trim())
    if (!shareToken.isNullOrEmpty()) pairs.add("shareToken" to shareToken.trim())
    if (clearToken) pairs.add("clearToken" to true)
    return JsonValue.of(*pairs.toTypedArray())
}

data class CardShareInfo(
    val sourceKey: String,
    val cardId: String,
    val slug: String,
    val shareUrl: String,
    val serverUrl: String = "",
    val title: String,
    val publishedHash: String = "",
    val currentHash: String = "",
    val visibility: String = "unlisted",
    val viewCount: Int = 0,
    val expiresAt: String,
    val createdAt: String = "",
    val updatedAt: String,
) {
    val isPasscodeProtected: Boolean get() = visibility == "passcode"

    /**
     * True when local card content differs from [publishedHash]:
     * - If backend populated [currentHash] (managed `cardId` cards), compare it to [publishedHash].
     * - Otherwise, for raw HTML widgets without `cardId`, compare SHA-256 of [rawHtml] to [publishedHash].
     */
    fun hasLocalUpdate(rawHtml: String? = null): Boolean {
        if (publishedHash.isEmpty()) return false
        if (currentHash.isNotEmpty()) return !currentHash.equals(publishedHash, ignoreCase = true)
        if (!rawHtml.isNullOrEmpty() && cardId.isEmpty()) {
            return !sha256Hex(rawHtml).equals(publishedHash, ignoreCase = true)
        }
        return false
    }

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
                serverUrl = v["serverUrl"]?.string ?: "",
                title = v["title"]?.string ?: "",
                publishedHash = v["publishedHash"]?.string ?: "",
                currentHash = v["currentHash"]?.string ?: "",
                visibility = v["visibility"]?.string?.takeIf { it.isNotEmpty() } ?: "unlisted",
                viewCount = (v["viewCount"]?.int ?: 0).coerceAtLeast(0),
                expiresAt = v["expiresAt"]?.string ?: "",
                createdAt = v["createdAt"]?.string ?: "",
                updatedAt = v["updatedAt"]?.string ?: "",
            )
        }
    }
}

data class CardShareConfig(
    val shareServerUrl: String = "",
    val defaultShareServerUrl: String = DEFAULT_SHARE_SERVER_URL,
    val hasToken: Boolean = false,
) {
    val effectiveServerUrl: String get() = shareServerUrl.ifBlank { defaultShareServerUrl }

    companion object {
        const val DEFAULT_SHARE_SERVER_URL = "https://share.alma.now"

        fun from(v: JsonValue?): CardShareConfig? {
            if (v == null || v !is JsonValue.Obj) return null
            val def = v["defaultShareServerUrl"]?.string?.takeIf { it.isNotEmpty() } ?: DEFAULT_SHARE_SERVER_URL
            return CardShareConfig(
                shareServerUrl = v["shareServerUrl"]?.string.orEmpty(),
                defaultShareServerUrl = def,
                hasToken = v["hasToken"]?.bool == true,
            )
        }
    }
}

object CardShareStore {
    const val PRIMARY_BACKEND_KEY = "__primary__"

    val shares = sharedStateMapOf<String, CardShareInfo>()
    val busy = sharedStateMapOf<String, Boolean>()
    val errors = sharedStateMapOf<String, String>()
    val loaded = sharedStateMapOf<String, Boolean>()
    val serverUrls = sharedStateMapOf<String, String>()
    val configs = sharedStateMapOf<String, CardShareConfig>()

    fun backendKey(computer: String?): String = computer?.takeIf { it.isNotEmpty() } ?: PRIMARY_BACKEND_KEY

    fun bucketKey(computer: String?, sourceKey: String): String = "${backendKey(computer)}|$sourceKey"

    private fun bucketPrefix(computer: String?): String = "${backendKey(computer)}|"

    fun shareFor(computer: String?, sourceKey: String): CardShareInfo? = shares[bucketKey(computer, sourceKey)]

    fun isBusy(computer: String?, sourceKey: String): Boolean = busy[bucketKey(computer, sourceKey)] == true

    fun errorFor(computer: String?, sourceKey: String): String? = errors[bucketKey(computer, sourceKey)]

    fun isLoaded(computer: String?): Boolean = loaded[backendKey(computer)] == true

    fun serverUrlFor(computer: String?): String? = serverUrls[backendKey(computer)]

    fun configFor(computer: String?): CardShareConfig? = configs[backendKey(computer)]

    fun sharesFor(computer: String?): List<CardShareInfo> {
        val prefix = bucketPrefix(computer)
        return shares.entries
            .asSequence()
            .filter { it.key.startsWith(prefix) }
            .map { it.value }
            .sortedWith(compareByDescending<CardShareInfo> { it.updatedAt }.thenByDescending { it.createdAt }.thenBy { it.title })
            .toList()
    }

    fun invalidateLoaded(computer: String? = null) {
        loaded.remove(backendKey(computer))
    }

    fun reset(computer: String? = null) {
        val bk = backendKey(computer)
        val prefix = "$bk|"
        shares.keys.filter { it.startsWith(prefix) }.forEach { shares.remove(it) }
        busy.keys.filter { it.startsWith(prefix) }.forEach { busy.remove(it) }
        errors.keys.filter { it.startsWith(prefix) }.forEach { errors.remove(it) }
        loaded.remove(bk)
        serverUrls.remove(bk)
        configs.remove(bk)
    }

    internal fun resetAll() {
        shares.clear()
        busy.clear()
        errors.clear()
        loaded.clear()
        serverUrls.clear()
        configs.clear()
    }

    fun applyEvent(data: JsonValue, computer: String? = null) {
        val sk = data["sourceKey"]?.string?.takeIf { it.isNotEmpty() } ?: return
        val ck = bucketKey(computer, sk)
        if (data["revoked"]?.bool == true) {
            shares.remove(ck)
            return
        }
        CardShareInfo.from(data["share"])?.let { shares[ck] = it }
    }

    private fun replaceBucket(computer: String?, items: List<CardShareInfo>, serverUrl: String?) {
        val bk = backendKey(computer)
        val prefix = "$bk|"
        val fresh = LinkedHashMap<String, CardShareInfo>(items.size)
        for (item in items) {
            fresh["$prefix${item.sourceKey}"] = item
        }
        shares.keys.filter { it.startsWith(prefix) && it !in fresh }.forEach { shares.remove(it) }
        for ((k, v) in fresh) shares[k] = v
        if (!serverUrl.isNullOrEmpty()) serverUrls[bk] = serverUrl
        loaded[bk] = true
    }

    suspend fun loadIfNeeded(backend: Backend, computer: String? = null) {
        val bk = backendKey(computer)
        if (loaded[bk] == true) return
        loaded[bk] = true
        try {
            val r = backend.get("/api/cards/shares")
            if (r.isOK) {
                val items = r.json?.get("shares")?.array.orEmpty().mapNotNull { CardShareInfo.from(it) }
                replaceBucket(computer, items, r.json?.get("serverUrl")?.string)
            } else {
                loaded.remove(bk)
            }
        } catch (e: kotlinx.coroutines.CancellationException) {
            loaded.remove(bk)
            throw e
        } catch (_: Throwable) {
            loaded.remove(bk)
        }
    }

    suspend fun refresh(backend: Backend, computer: String? = null): Boolean {
        return try {
            val r = backend.get("/api/cards/shares?refresh=1")
            if (r.isOK) {
                val items = r.json?.get("shares")?.array.orEmpty().mapNotNull { CardShareInfo.from(it) }
                replaceBucket(computer, items, r.json?.get("serverUrl")?.string)
                true
            } else {
                false
            }
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (_: Throwable) {
            false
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
        expiresInDays: Int? = null,
        passcode: String? = null,
        computer: String? = null,
    ): CardShareInfo? {
        val ck = bucketKey(computer, sourceKey)
        if (busy[ck] == true) return shares[ck]
        busy[ck] = true
        errors.remove(ck)
        return try {
            val body = buildShareCreatePayload(
                sourceKey = sourceKey,
                cardID = cardID,
                title = title,
                description = description,
                html = html,
                herdrPane = herdrPane,
                herdrPath = herdrPath,
                dark = dark,
                expiresInDays = expiresInDays,
                passcode = passcode,
            )
            val r = backend.post("/api/cards/share", body)
            val info = if (r.isOK) CardShareInfo.from(r.json) else null
            if (info != null) {
                shares[ck] = info
                info
            } else {
                errors[ck] = r.json?.get("error")?.string ?: "Share failed (${r.status})"
                null
            }
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (t: Throwable) {
            errors[ck] = t.message ?: "Share failed"
            null
        } finally {
            busy.remove(ck)
        }
    }

    suspend fun updateExpiry(
        backend: Backend,
        sourceKey: String,
        slug: String,
        days: Int,
        computer: String? = null,
    ): CardShareInfo? {
        val ck = bucketKey(computer, sourceKey)
        if (busy[ck] == true) return shares[ck]
        busy[ck] = true
        errors.remove(ck)
        return try {
            val body = buildSharePatchPayload(sourceKey = sourceKey, slug = slug, expiresInDays = days)
            val r = backend.request("PATCH", "/api/cards/share", mapOf("content-type" to "application/json"), body.encoded())
            val info = if (r.isOK) CardShareInfo.from(r.json) else null
            if (info != null) {
                shares[ck] = info
                info
            } else {
                errors[ck] = r.json?.get("error")?.string ?: "Failed to update expiry"
                null
            }
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (t: Throwable) {
            errors[ck] = t.message ?: "Failed to update expiry"
            null
        } finally {
            busy.remove(ck)
        }
    }

    suspend fun updatePasscode(
        backend: Backend,
        computer: String?,
        sourceKey: String,
        slug: String,
        passcode: String,
    ): CardShareInfo? {
        val ck = bucketKey(computer, sourceKey)
        if (busy[ck] == true) return shares[ck]
        busy[ck] = true
        errors.remove(ck)
        return try {
            val body = buildSharePatchPayload(sourceKey = sourceKey, slug = slug, passcode = passcode)
            val r = backend.request("PATCH", "/api/cards/share", mapOf("content-type" to "application/json"), body.encoded())
            val info = if (r.isOK) CardShareInfo.from(r.json) else null
            if (info != null) {
                shares[ck] = info
                info
            } else {
                errors[ck] = r.json?.get("error")?.string ?: "Failed to update passcode"
                null
            }
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (t: Throwable) {
            errors[ck] = t.message ?: "Failed to update passcode"
            null
        } finally {
            busy.remove(ck)
        }
    }

    suspend fun unshare(
        backend: Backend,
        sourceKey: String,
        slug: String,
        computer: String? = null,
    ): Boolean {
        val ck = bucketKey(computer, sourceKey)
        if (busy[ck] == true) return false
        busy[ck] = true
        errors.remove(ck)
        return try {
            val q = "sourceKey=${URLEncoder.encode(sourceKey, "UTF-8")}&slug=${URLEncoder.encode(slug, "UTF-8")}"
            val r = backend.delete("/api/cards/share?$q")
            if (r.isOK) {
                shares.remove(ck)
                true
            } else {
                errors[ck] = r.json?.get("error")?.string ?: "Failed to stop sharing"
                false
            }
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (t: Throwable) {
            errors[ck] = t.message ?: "Failed to stop sharing"
            false
        } finally {
            busy.remove(ck)
        }
    }

    suspend fun loadConfig(backend: Backend, computer: String? = null): Result<CardShareConfig> {
        val bk = backendKey(computer)
        return try {
            val r = backend.get("/api/cards/config")
            val cfg = if (r.isOK) CardShareConfig.from(r.json) else null
            if (cfg != null) {
                configs[bk] = cfg
                Result.success(cfg)
            } else {
                val msg = r.json?.get("error")?.string ?: "Failed to load share config (${r.status})"
                Result.failure(IllegalStateException(msg))
            }
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (t: Throwable) {
            Result.failure(t)
        }
    }

    suspend fun saveConfig(
        backend: Backend,
        computer: String? = null,
        shareServerUrl: String? = null,
        shareToken: String? = null,
        clearToken: Boolean = false,
    ): Result<CardShareConfig> {
        val bk = backendKey(computer)
        return try {
            val body = buildCardConfigPayload(
                shareServerUrl = shareServerUrl,
                shareToken = shareToken,
                clearToken = clearToken,
            )
            val r = backend.put("/api/cards/config", body)
            if (!r.isOK) {
                val msg = r.json?.get("error")?.string ?: "Failed to save share config (${r.status})"
                return Result.failure(IllegalStateException(msg))
            }
            val parsed = CardShareConfig.from(r.json)
            if (parsed != null) {
                configs[bk] = parsed
                Result.success(parsed)
            } else {
                loadConfig(backend, computer)
            }
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (t: Throwable) {
            Result.failure(t)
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
        (titleOverride ?: part?.widgetTitle ?: "").trim().ifEmpty { "Interactive card" }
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
    val storeComputer = computer ?: app?.pairing?.id

    var document by remember(key) { mutableStateOf<String?>(null) }
    var unsupported by remember(key) { mutableStateOf(false) }
    var showFullScreen by remember { mutableStateOf(false) }
    var showShareDialog by remember { mutableStateOf(false) }

    val share = CardShareStore.shareFor(storeComputer, sourceKey)
    val isBusy = CardShareStore.isBusy(storeComputer, sourceKey)
    val localHtmlForHash = if (cardID.isEmpty() && (herdrPane.isEmpty() || resolvedHTML == html)) html else null
    val hasUpdate = remember(share?.publishedHash, share?.currentHash, localHtmlForHash) {
        share?.hasLocalUpdate(localHtmlForHash) == true
    }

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
            val info = CardShareStore.share(
                backend = b,
                sourceKey = sourceKey,
                cardID = cardID,
                title = title,
                description = subtitle,
                html = html,
                herdrPane = herdrPane,
                herdrPath = herdrPath,
                dark = dark,
                computer = storeComputer,
            )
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
                                if (share.isPasscodeProtected) {
                                    Sym("lock.fill", 9.dp, green)
                                } else {
                                    Box(Modifier.size(6.dp).clip(CircleShape).background(green))
                                }
                                T("Shared", IosFont.caption2.copy(fontWeight = FontWeight.Medium), green, maxLines = 1)
                            }
                            if (hasUpdate) {
                                val amber = if (dark) Color(0xFFF59E0B) else Color(0xFFD97706)
                                Row(
                                    Modifier
                                        .clip(RoundedCornerShape(999.dp))
                                        .background(amber.copy(alpha = 0.15f))
                                        .clickable {
                                            Haptics.selection()
                                            showShareDialog = true
                                        }
                                        .padding(horizontal = 7.dp, vertical = 2.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                                ) {
                                    Box(Modifier.size(5.dp).clip(CircleShape).background(amber))
                                    T("Update", IosFont.caption2.copy(fontWeight = FontWeight.Medium), amber, maxLines = 1)
                                }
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
                                .semantics { contentDescription = L10n.tr("Open card full screen") }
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
                                .semantics { contentDescription = L10n.tr(if (share != null) "Manage shared link" else "Share as web page") }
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
        WidgetShareManageDialog(
            title = title,
            sourceKey = sourceKey,
            share = share,
            hasUpdate = hasUpdate,
            isBusy = isBusy,
            error = CardShareStore.errorFor(storeComputer, sourceKey),
            backend = backend,
            computer = storeComputer,
            onCopy = { url ->
                copyToClipboard(url)
                Haptics.notify(Haptics.Notify.Success)
            },
            onSystemShare = { url ->
                showShareDialog = false
                launchSystemShare(url)
            },
            onOpenUrl = { url ->
                runCatching {
                    context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                }
            },
            onRepublish = { publish(openSystemShare = false) },
            onDismiss = { showShareDialog = false },
        )
    }

    LaunchedEffect(key, backend, storeComputer) {
        if (backend != null) CardShareStore.loadIfNeeded(backend, storeComputer)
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

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun WidgetShareManageDialog(
    title: String,
    sourceKey: String,
    share: CardShareInfo?,
    hasUpdate: Boolean,
    isBusy: Boolean,
    error: String?,
    backend: Backend?,
    computer: String?,
    onCopy: (String) -> Unit,
    onSystemShare: (String) -> Unit,
    onOpenUrl: (String) -> Unit,
    /** Null where the card itself is not at hand (Settings). */
    onRepublish: (() -> Unit)?,
    onDismiss: () -> Unit,
) {
    val scope = rememberCoroutineScope()
    var passcodeDraft by remember(sourceKey) { mutableStateOf("") }
    var revealPasscode by remember(sourceKey) { mutableStateOf(false) }
    var copiedFeedback by remember { mutableStateOf(false) }

    LaunchedEffect(backend, computer) {
        if (backend != null) CardShareStore.refresh(backend, computer)
    }
    LaunchedEffect(copiedFeedback) {
        if (copiedFeedback) {
            delay(1_800)
            copiedFeedback = false
        }
    }


    Dialog(onDismissRequest = onDismiss) {
        FullRateWindow()
        val shape = RoundedCornerShape(16.dp)
        Column(
            Modifier
                .fillMaxWidth()
                .clip(shape)
                .background(Theme.Surface.card)
                .border(1.dp, Theme.Surface.separator, shape)
                .verticalScroll(rememberScrollState())
                .padding(18.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                T(
                    title,
                    IosFont.headline,
                    Theme.Text.primary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (isBusy) {
                    Spacer(Modifier.width(8.dp))
                    Spinner(SpinnerSize.small)
                }
            }

            if (!error.isNullOrEmpty()) {
                T(error, IosFont.footnote, Theme.Text.destructive)
            }

            if (share != null) {
                val expiry = remember(share.expiresAt) { formatShareExpiry(share.expiresAt) }
                val about = listOfNotNull(
                    formatViewCount(share.viewCount),
                    expiry.text,
                    if (share.isPasscodeProtected) "Passcode" else null,
                    if (hasUpdate) "Update available" else null,
                )
                T(about.joinToString(" · ") { L10n.tr(it) }, IosFont.footnote, Theme.Text.secondary)

                // URL box (tapping copies)
                Box(
                    Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(10.dp))
                        .background(Theme.Surface.code)
                        .clickable {
                            onCopy(share.shareUrl)
                            copiedFeedback = true
                        }
                        .padding(10.dp),
                ) {
                    T(
                        share.shareUrl,
                        IosFont.caption.copy(fontFamily = FontFamily.Monospace),
                        Theme.Text.primary,
                        maxLines = 2,
                    )
                }

                // Primary link actions
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    ShareActionChip(if (copiedFeedback) "checkmark" else "doc.on.doc", if (copiedFeedback) "Copied" else "Copy") {
                        onCopy(share.shareUrl)
                        copiedFeedback = true
                    }
                    ShareActionChip("square.and.arrow.up", "Share") {
                        onSystemShare(share.shareUrl)
                    }
                    ShareActionChip("globe", "Open") {
                        onOpenUrl(share.shareUrl)
                    }
                    if (onRepublish != null) {
                        ShareActionChip(
                            icon = "arrow.clockwise",
                            label = "Update",
                            enabled = !isBusy && backend != null,
                        ) {
                            onRepublish()
                        }
                    }
                }

                // Expiration selector
                Row(
                    Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    T("Expires", IosFont.caption, Theme.Text.secondary, modifier = Modifier.padding(end = 2.dp))
                    for ((days, label) in listOf(0 to "Never", 7 to "7d", 30 to "30d")) {
                        ShareActionChip(null, label, enabled = !isBusy && backend != null) {
                            val b = backend ?: return@ShareActionChip
                            scope.launch {
                                val updated = CardShareStore.updateExpiry(b, sourceKey, share.slug, days, computer)
                                if (updated != null) Haptics.notify(Haptics.Notify.Success)
                            }
                        }
                    }
                }

                Hairline()

                // Passcode protection controls
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    T("Passcode protection", IosFont.footnote.copy(fontWeight = FontWeight.Medium), Theme.Text.primary)

                    fun submitPasscode() {
                        val b = backend ?: return
                        val code = passcodeDraft.trim()
                        if (code.isEmpty() || isBusy) return
                        scope.launch {
                            val updated = CardShareStore.updatePasscode(b, computer, sourceKey, share.slug, code)
                            if (updated != null) {
                                passcodeDraft = ""
                                Haptics.notify(Haptics.Notify.Success)
                            } else {
                                Haptics.notify(Haptics.Notify.Error)
                            }
                        }
                    }

                    Row(
                        Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(10.dp))
                            .background(Theme.Surface.code)
                            .border(1.dp, Theme.Surface.separator, RoundedCornerShape(10.dp))
                            .padding(horizontal = 10.dp, vertical = 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Box(Modifier.weight(1f), contentAlignment = Alignment.CenterStart) {
                            if (passcodeDraft.isEmpty()) {
                                T(
                                    if (share.isPasscodeProtected) "New passcode" else "Enter passcode",
                                    IosFont.footnote,
                                    Sys.tertiaryLabel,
                                    maxLines = 1,
                                )
                            }
                            BasicTextField(
                                value = passcodeDraft,
                                onValueChange = { passcodeDraft = it.replace("\n", "") },
                                modifier = Modifier.fillMaxWidth(),
                                singleLine = true,
                                textStyle = IosFont.footnote.copy(color = Theme.Text.primary),
                                cursorBrush = SolidColor(Theme.accent),
                                visualTransformation = if (revealPasscode) VisualTransformation.None else PasswordVisualTransformation(),
                                keyboardOptions = KeyboardOptions(
                                    autoCorrectEnabled = false,
                                    keyboardType = KeyboardType.Password,
                                    imeAction = ImeAction.Done,
                                ),
                                keyboardActions = KeyboardActions(onDone = { submitPasscode() }),
                            )
                        }
                        if (passcodeDraft.isNotEmpty()) {
                            T(
                                if (revealPasscode) "Hide" else "Show",
                                IosFont.caption.copy(fontWeight = FontWeight.Medium),
                                Theme.Text.secondary,
                                modifier = Modifier
                                    .clickable { revealPasscode = !revealPasscode }
                                    .padding(horizontal = 4.dp, vertical = 2.dp),
                            )
                        }
                    }

                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        val canSet = passcodeDraft.trim().isNotEmpty() && !isBusy && backend != null
                        ShareActionChip(
                            icon = "lock.fill",
                            label = if (share.isPasscodeProtected) "Change passcode" else "Set passcode",
                            enabled = canSet,
                        ) { submitPasscode() }

                        if (share.isPasscodeProtected) {
                            ShareActionChip(
                                icon = "lock",
                                label = "Remove passcode",
                                destructive = true,
                                enabled = !isBusy && backend != null,
                            ) {
                                val b = backend ?: return@ShareActionChip
                                scope.launch {
                                    val updated = CardShareStore.updatePasscode(b, computer, sourceKey, share.slug, "")
                                    if (updated != null) {
                                        passcodeDraft = ""
                                        Haptics.notify(Haptics.Notify.Success)
                                    } else {
                                        Haptics.notify(Haptics.Notify.Error)
                                    }
                                }
                            }
                        }
                    }
                }

                Hairline()

                Row(
                    Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    ShareActionChip("trash", "Stop sharing", destructive = true, enabled = !isBusy && backend != null) {
                        val b = backend ?: return@ShareActionChip
                        scope.launch {
                            val ok = CardShareStore.unshare(b, sourceKey, share.slug, computer)
                            if (ok) {
                                Haptics.impact()
                                onDismiss()
                            }
                        }
                    }
                    T(
                        "Done",
                        IosFont.subheadline.copy(fontWeight = FontWeight.SemiBold),
                        Theme.accent,
                        modifier = Modifier.clickable(onClick = onDismiss).padding(8.dp),
                    )
                }
            } else {
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                    T(
                        "Close",
                        IosFont.subheadline.copy(fontWeight = FontWeight.SemiBold),
                        Theme.accent,
                        modifier = Modifier.clickable(onClick = onDismiss).padding(8.dp),
                    )
                }
            }
        }
    }
}

@Composable
internal fun ShareActionChip(
    icon: String?,
    label: String,
    destructive: Boolean = false,
    enabled: Boolean = true,
    onClick: () -> Unit,
) {
    val fg = when {
        !enabled -> Theme.Text.tertiary
        destructive -> Theme.Text.destructive
        else -> Theme.Text.primary
    }
    val border = if (enabled) Theme.Surface.separator else Theme.Surface.separator.copy(alpha = 0.6f)
    val shape = RoundedCornerShape(8.dp)
    Row(
        Modifier
            .clip(shape)
            .border(1.dp, border, shape)
            .clickable(enabled = enabled, onClick = onClick)
            .padding(horizontal = 10.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        if (icon != null) Sym(icon, 13.dp, fg)
        T(label, IosFont.caption.copy(fontWeight = FontWeight.Medium), fg, maxLines = 1)
    }
}

@Composable
internal fun WidgetFrame(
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
