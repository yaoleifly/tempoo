// A ```mermaid fence drawn as its diagram: mermaid.js (assets/mermaid, the
// same page as iOS's Mermaid folder) renders it in a web view sized to the
// picture. While the fence is still streaming, or if mermaid cannot parse
// it, the code shows instead. A tap opens the diagram full screen, where it
// pans and pinches. Port of ios-native's Markdown/MermaidBlockView.swift.
// (X: @zzzjjy2011)

package me.yetone.alma.markdown

import android.annotation.SuppressLint
import android.content.Context
import android.graphics.Color as AColor
import android.os.Handler
import android.os.Looper
import android.view.MotionEvent
import android.view.View
import android.webkit.JavascriptInterface
import android.webkit.RenderProcessGoneDetail
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.systemBarsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.design.FullScreenCover
import me.yetone.alma.design.Hairline
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Motion
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.copySweep
import me.yetone.alma.design.hairlineWidth
import me.yetone.alma.design.medium
import me.yetone.alma.design.pressable
import me.yetone.alma.design.semibold
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue
import org.json.JSONObject

/** Last measured heights, so a row scrolled back into view keeps its size, and the fences mermaid can't draw. */
internal object MermaidCache {
    val heights = HashMap<String, Int>()
    val failed = HashSet<String>()
    fun key(code: String, dark: Boolean) = "${if (dark) "d" else "l"}${code.hashCode()}"
}

/** Whether a fence is a mermaid diagram. */
internal fun isMermaidFence(source: String): Boolean =
    source.substringBefore('\n').dropWhile { it == '`' || it == '~' || it == ' ' }.trim().lowercase() == "mermaid"

@Composable
fun MermaidBlockView(source: String, code: String) {
    val dark = LocalDark.current
    val key = MermaidCache.key(code, dark)
    var failed by remember(key) { mutableStateOf(key in MermaidCache.failed) }
    var height by remember(key) { mutableStateOf(MermaidCache.heights[key] ?: 0) }
    var showCode by remember { mutableStateOf(false) }
    var full by remember { mutableStateOf(false) }
    var copied by remember { mutableStateOf(false) }
    var copySeq by remember { mutableIntStateOf(0) }
    var copyJob by remember { mutableStateOf<Job?>(null) }
    val clipboard = LocalClipboardManager.current
    val scope = rememberCoroutineScope()

    if (failed) {
        CodeBlockView(source, streaming = false, diagram = false)
        return
    }
    val shape = RoundedCornerShape(Theme.Radius.code)
    Column(
        Modifier.fillMaxWidth()
            .clip(shape)
            .background(Theme.Surface.codeBlock)
            .border(hairlineWidth, Theme.Surface.codeEdge, shape),
    ) {
        Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
            T("mermaid", IosFont.caption.medium, Sys.secondaryLabel)
            Spacer(Modifier.weight(1f))
            HeaderButton(if (showCode) "point.3.connected.trianglepath.dotted" else "chevron.left.forwardslash.chevron.right") { showCode = !showCode }
            HeaderButton(if (copied) "checkmark" else "doc.on.doc", if (copied) Motion.copiedTint(dark) else null) {
                clipboard.setText(AnnotatedString(code))
                Haptics.impact(Haptics.Impact.Light)
                copyJob?.cancel()
                copySeq += 1
                copied = true
                copyJob = scope.launch { delay(1500); copied = false }
            }
        }
        Hairline()
        Box(Modifier.fillMaxWidth().copySweep(copySeq, dark)) {
            if (showCode) {
                Box(Modifier.horizontalScroll(rememberScrollState())) {
                    Box(Modifier.padding(12.dp)) { HighlightedCode(code, "mermaid", false) }
                }
            } else {
                // The page draws the picture; touches belong to the row, so the
                // chat scrolls through it and a tap opens it full screen.
                Box(
                    Modifier.fillMaxWidth()
                        .height(if (height > 0) height.dp else 120.dp)
                    .semantics { contentDescription = "Diagram"; testTag = "mermaidDiagram" }
                    .pressable(scale = 1f, dim = 1f) { full = true },
                contentAlignment = Alignment.Center,
            ) {
                MermaidWebView(code, dark, full = false, Modifier.fillMaxSize().alpha(if (height > 0) 1f else 0f)) { type, h ->
                    when (type) {
                        "size" -> if (h > 0 && kotlin.math.abs(h - height) >= 1) {
                            height = h
                            MermaidCache.heights[key] = h
                        }
                        "error" -> {
                            MermaidCache.failed += key
                            failed = true
                        }
                    }
                }
                if (height == 0) CircularProgressIndicator(Modifier.size(20.dp), color = Sys.secondaryLabel, strokeWidth = 2.dp)
            }
        }
        }
    }
    if (full) MermaidFullView(code, dark) { full = false }
}

@Composable
private fun HeaderButton(symbol: String, tint: Color? = null, action: () -> Unit) {
    Box(Modifier.size(28.dp, 24.dp).pressable(scale = 0.92f, dim = 0.75f, onClick = action), contentAlignment = Alignment.Center) {
        AnimatedContent(
            targetState = symbol,
            transitionSpec = {
                (scaleIn(initialScale = 0.9f, animationSpec = Motion.pop()) + fadeIn(tween(150, easing = Motion.enter)))
                    .togetherWith(scaleOut(targetScale = 0.9f, animationSpec = tween(110, easing = Motion.enter)) + fadeOut(tween(110, easing = Motion.enter)))
            },
            label = "mermaid-hdr-ic",
        ) { sym ->
            Sym(sym, IosFont.caption.semibold, tint ?: Sys.secondaryLabel)
        }
    }
}

@Composable
private fun MermaidFullView(code: String, dark: Boolean, onClose: () -> Unit) {
    FullScreenCover(true, onClose, inPage = true) {
        me.yetone.alma.design.HidesWhatItCovers()
        Box(Modifier.fillMaxSize().background(Theme.Surface.codeBlock)) {
            MermaidWebView(code, dark, full = true, Modifier.fillMaxSize().systemBarsPadding()) { _, _ -> }
            Box(
                Modifier.systemBarsPadding().padding(16.dp).align(Alignment.TopEnd)
                    .size(40.dp).clip(CircleShape).background(Theme.Surface.codeEdge.copy(alpha = 0.6f))
                    .semantics { contentDescription = "Close" }
                    .pressable(onClick = onClose),
                contentAlignment = Alignment.Center,
            ) { Sym("xmark", IosFont.body.semibold, Sys.label) }
        }
    }
}

/** A web view that leaves every touch to the row it sits in. */
private class InertWebView(context: Context) : WebView(context) {
    @SuppressLint("ClickableViewAccessibility")
    override fun onTouchEvent(event: MotionEvent?) = false
    override fun dispatchTouchEvent(event: MotionEvent?) = false
}

private object MermaidPage {
    @Volatile private var html: String? = null
    @Volatile private var warmStarted = false
    private val warmScope = kotlinx.coroutines.CoroutineScope(kotlinx.coroutines.SupervisorJob() + kotlinx.coroutines.Dispatchers.IO)

    fun warm(context: Context) {
        if (html != null || warmStarted) return
        warmStarted = true
        val app = context.applicationContext
        warmScope.launch { html(app) }
    }

    fun html(context: Context): String =
        html ?: synchronized(this) {
            html ?: context.assets.open("mermaid/index.html").bufferedReader().use { it.readText() }.also { html = it }
        }

    fun cachedDocument(code: String, dark: Boolean, full: Boolean): String? {
        val template = html ?: return null
        return buildDocument(template, code, dark, full)
    }

    /** The page with its fence: the config is set before mermaid.js runs, as iOS's user script does. */
    fun document(context: Context, code: String, dark: Boolean, full: Boolean): String =
        buildDocument(html(context), code, dark, full)

    private fun buildDocument(template: String, code: String, dark: Boolean, full: Boolean): String {
        val cfg = JSONObject().put("code", code).put("dark", dark).put("full", full).toString().replace("</", "<\\/")
        return template.replaceFirst("<head>", "<head>\n<script>window.__almaMermaid = $cfg;</script>")
    }
}

@SuppressLint("SetJavaScriptEnabled")
@Composable
private fun MermaidWebView(code: String, dark: Boolean, full: Boolean, modifier: Modifier, onMessage: (String, Int) -> Unit) {
    val context = androidx.compose.ui.platform.LocalContext.current
    val sig = "$dark$full$code"
    val doc by androidx.compose.runtime.produceState(
        initialValue = remember(sig) { MermaidPage.cachedDocument(code, dark, full) },
        sig,
    ) {
        if (value != null) return@produceState
        MermaidPage.warm(context)
        value = kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) {
            MermaidPage.document(context, code, dark, full)
        }
    }
    AndroidView(
        modifier = modifier,
        factory = { ctx ->
            val web: WebView = if (full) WebView(ctx) else InertWebView(ctx)
            web.apply {
                setBackgroundColor(AColor.TRANSPARENT)
                isVerticalScrollBarEnabled = false
                isHorizontalScrollBarEnabled = false
                overScrollMode = View.OVER_SCROLL_NEVER
                settings.javaScriptEnabled = true
                if (full) {
                    settings.setSupportZoom(true)
                    settings.builtInZoomControls = true
                    settings.displayZoomControls = false
                    settings.useWideViewPort = true
                    settings.loadWithOverviewMode = false
                }
                val main = Handler(Looper.getMainLooper())
                addJavascriptInterface(object {
                    @JavascriptInterface
                    fun postMessage(json: String) {
                        val body = JsonValue.parse(json) as? JsonValue.Obj ?: return
                        val type = (body.value["type"] as? JsonValue.Str)?.value ?: return
                        val h = (body.value["height"] as? JsonValue.Num)?.value?.let { kotlin.math.ceil(it).toInt() } ?: 0
                        main.post { (tag as? Bridge)?.onMessage?.invoke(type, h) }
                    }
                }, "AlmaMermaid")
                webViewClient = object : WebViewClient() {
                    override fun shouldOverrideUrlLoading(view: WebView, request: android.webkit.WebResourceRequest) = true

                    // A renderer killed under memory pressure must not take the
                    // app with it (see WidgetView): the fence falls back to its code.
                    override fun onRenderProcessGone(view: WebView, detail: RenderProcessGoneDetail?): Boolean {
                        main.post { (view.tag as? Bridge)?.onMessage?.invoke("error", 0) }
                        return true
                    }
                }
            }
        },
        update = { web ->
            val bridge = (web.tag as? Bridge) ?: Bridge().also { web.tag = it }
            bridge.onMessage = onMessage
            val htmlDoc = doc
            if (htmlDoc != null && bridge.loaded != sig) {
                bridge.loaded = sig
                web.loadDataWithBaseURL(
                    "file:///android_asset/mermaid/",
                    htmlDoc,
                    "text/html", "utf-8", null,
                )
            }
        },
        onRelease = { web -> web.removeJavascriptInterface("AlmaMermaid"); web.destroy() },
    )
}

private class Bridge {
    var loaded: String? = null
    var onMessage: (String, Int) -> Unit = { _, _ -> }
}
