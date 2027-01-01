// Alma herself: the line-art character, animated (breathing, blinking,
// glances, hair that swings when she moves her head). The animation is a
// WebGL page in the app's assets (mascot/); this hosts it and tells it
// what the conversation is doing. Port of Personal/MascotView.swift.

package me.yetone.alma.personal

import android.annotation.SuppressLint
import android.content.Context
import android.graphics.Color as AColor
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithCache
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.ImageShader
import androidx.compose.ui.graphics.ShaderBrush
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.Alignment
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.background
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.customActions
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewOutcomeReceiver
import androidx.webkit.WebViewStartUpConfig
import androidx.webkit.WebViewStartUpResult
import androidx.webkit.WebViewStartupException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.chat.MessageRole
import me.yetone.alma.chat.PartKind
import me.yetone.alma.chat.ThreadModel
import me.yetone.alma.design.Theme

enum class MascotMood(val raw: String) {
    Idle("idle"), Listen("listen"), Think("think"), Speak("speak"), Happy("happy"),
    // feelings, read from the conversation (MascotCue)
    Shy("shy"), Angry("angry"), Busy("busy"), Relaxed("relaxed"), Embarrassed("embarrassed"), Nervous("nervous"), Scared("scared"),
    Tired("tired"), Exhausted("exhausted"), Sob("sob"), Wronged("wronged"), Hurt("hurt"), Like("like"), Smitten("smitten"), Love("love"), Lewd("lewd");

    companion object {
        /** Moods a reply leaves her in until you act, not a two-second flash. */
        val lingering = setOf(Relaxed, Tired, Exhausted, Sob, Wronged, Hurt, Smitten, Love)
    }
}

/**
 * What a line of the conversation makes her feel. Emoji are the strongest
 * signal (Alma uses them in her own replies); then words, Chinese and
 * English. null when nothing in it is about feelings.
 */
object MascotCue {
    private class Entry(val mood: MascotMood, val emoji: List<String>, val words: List<String>)

    private val table = listOf(
        Entry(
            MascotMood.Shy, listOf("😳", "☺️", "😊", "🙈"),
            listOf("害羞", "脸红", "被夸", "好可爱", "真可爱", "你真好", "夸我", "真棒", "好厉害", "太厉害", "谢谢你", "辛苦了", "you're cute", "so cute", "thank you so much", "you're amazing", "good job", "well done"),
        ),
        Entry(
            MascotMood.Love, listOf("❤️", "💕", "💞", "💖", "🥰", "😘", "💘"),
            listOf("爱你", "我爱", "爱情", "恋爱", "心动", "亲亲", "抱抱", "么么哒", "love you", "in love", "kiss", "hugs"),
        ),
        Entry(
            MascotMood.Like, listOf("💗", "👍🏻", "🫶", "💓"),
            listOf("喜欢你", "喜欢", "好喜欢", "超喜欢", "i like", "like it", "love it", "fond of"),
        ),
        Entry(
            MascotMood.Smitten, listOf("😍", "🤩"),
            listOf("痴迷", "着迷", "迷上", "沉迷", "入迷", "上头", "太美", "好美", "绝美", "obsessed", "smitten", "gorgeous", "stunning"),
        ),
        Entry(
            MascotMood.Lewd, listOf("🤤", "😏", "🫦", "👙"),
            listOf("好色", "色色", "涩涩", "色狼", "变态", "流鼻血", "lewd", "pervert", "naughty", "horny"),
        ),
        Entry(
            MascotMood.Sob, listOf("😭"),
            listOf("爆哭", "大哭", "哭死", "呜呜呜", "哇哇", "泪崩", "破防", "崩溃", "sobbing", "crying", "in tears"),
        ),
        Entry(
            MascotMood.Wronged, listOf("🥺", "😢", "😞"),
            listOf("委屈", "冤枉", "不公平", "凭什么", "又怪我", "不是我的错", "受委屈", "呜呜", "unfair", "not my fault", "wronged"),
        ),
        Entry(
            MascotMood.Hurt, listOf("🤕", "🩹", "🤒", "😣"),
            listOf("受伤", "好疼", "疼死", "痛死", "摔了", "撞到", "划伤", "流血", "生病", "发烧", "hurt", "ouch", "injur", "painful", "bleeding"),
        ),
        Entry(
            MascotMood.Exhausted, listOf("😵", "🫠", "😩", "😫"),
            listOf("疲惫", "精疲力尽", "筋疲力尽", "累死", "累瘫", "身体被掏空", "通宵", "熬夜", "撑不住", "exhausted", "burned out", "burnt out", "drained", "all-nighter"),
        ),
        Entry(
            MascotMood.Tired, listOf("😪", "🥱", "😮‍💨", "😴", "💤", "🌙", "🛌"),
            listOf("劳累", "好累", "有点累", "累了", "困了", "好困", "犯困", "困死", "该睡", "睡了", "睡觉", "睡吧", "去睡", "晚安", "哈欠", "加班", "忙了一天", "tired", "sleepy", "go to bed", "bedtime", "good night", "long day", "overtime"),
        ),
        Entry(
            MascotMood.Angry, listOf("😠", "😡", "🤬", "💢", "😤"),
            listOf("生气", "气死", "可恶", "滚", "闭嘴", "笨蛋", "蠢", "垃圾", "废物", "哼", "烦死", "你怎么又", "shut up", "stupid", "idiot", "useless", "angry", "wtf"),
        ),
        Entry(
            MascotMood.Embarrassed, listOf("😅", "🫣", "😓", "🙃", "😬"),
            listOf("尴尬", "抱歉", "对不起", "不好意思", "我搞错", "我弄错", "是我的错", "翻车", "失误", "说错了", "oops", "my bad", "sorry", "i apologize", "my mistake", "awkward"),
        ),
        Entry(
            MascotMood.Scared, listOf("😱", "😨", "😰", "👻", "💀"),
            listOf("害怕", "吓", "恐怖", "可怕", "鬼", "危险", "rm -rf", "格式化", "删库", "全部删除", "不可恢复", "无法恢复", "scary", "terrif", "dangerous", "irreversible", "can't be undone", "cannot be undone"),
        ),
        Entry(
            MascotMood.Nervous, listOf("😟", "😥", "😖"),
            listOf("紧张", "着急", "急", "赶紧", "马上", "快点", "来不及", "截止", "deadline", "紧急", "千万别", "小心", "确认一下", "需要你确认", "urgent", "asap", "hurry", "nervous", "careful", "please confirm"),
        ),
        Entry(
            MascotMood.Relaxed, listOf("😌", "☕", "🍵", "🛀", "🌿"),
            listOf("惬意", "放松", "休息", "慢慢来", "不急", "周末", "喝茶", "咖啡", "躺平", "舒服", "悠闲", "relax", "chill", "take it easy", "weekend", "cozy"),
        ),
        Entry(
            MascotMood.Happy, listOf("😄", "😁", "🎉", "🥳", "✨", "👍", "✅", "😆", "🤩"),
            listOf("太好了", "哈哈", "开心", "高兴", "成功", "搞定", "完成了", "好耶", "棒", "恭喜", "nice", "great", "awesome", "yay", "done!", "congrat", "haha"),
        ),
    )

    fun feeling(text: String): MascotMood? {
        if (text.isEmpty()) return null
        val lower = text.lowercase()
        var best: MascotMood? = null
        var bestScore = 0
        for (e in table) {
            var score = 0
            for (x in e.emoji) if (text.contains(x)) score += 3
            for (w in e.words) if (lower.contains(w)) score += 2
            if (score > 0 && score > bestScore) { best = e.mood; bestScore = score }
        }
        return best
    }
}

/**
 * Serves the mascot folder from assets under a fixed https origin, so the
 * page and its images share an origin (WebGL refuses art it may not read,
 * and fetch does not work on file URLs).
 */
private class MascotClient(
    private val context: Context,
    /** The mood the page should show now (null before the first). */
    private val mood: () -> MascotMood?,
    /** Whether she holds still (visual effects off). */
    private val still: () -> Boolean,
    /** Whether the host layer/activity is paused or covered. */
    private val paused: () -> Boolean,
    /** The page's renderer died: this WebView is unusable, build a new one. */
    private val onGone: () -> Unit,
) : WebViewClient() {
    /**
     * A mood sent while the page was still loading went to the blank page
     * before it, so a face that has just appeared would show her ordinary
     * self while every other face of her on screen is sleepy. Say it again
     * now that the page is here.
     */
    override fun onPageFinished(view: WebView, url: String?) {
        // Holding still and pause state too: a reload keeps the URL it was first built with.
        val s = still()
        val p = paused()
        view.evaluateJavascript("window.__still=$s;window.__paused=$p;window.alma&&window.alma.still($s);window.alma&&window.alma.setPaused&&window.alma.setPaused($p)", null)
        val m = mood() ?: return
        view.evaluateJavascript("window.__mood='${m.raw}';window.alma&&window.alma.setMood('${m.raw}')", null)
    }

    /**
     * Android kills a WebView's renderer under memory pressure; the view
     * then keeps her last frame, frozen, and can't be reloaded. Drop it and
     * let the host build her again (the new page gets the mood on load).
     */
    override fun onRenderProcessGone(view: WebView, detail: android.webkit.RenderProcessGoneDetail?): Boolean {
        onGone()  // the host drops this view (and destroys it) on the next composition
        return true
    }

    override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse? {
        val url = request.url
        if (url.host != HOST) return null
        // Only a plain name inside the folder.
        val name = url.lastPathSegment ?: return null
        if (name.contains('/') || name.startsWith(".")) return null
        val type = when (name.substringAfterLast('.')) {
            "html" -> "text/html"
            "png" -> "image/png"
            "json" -> "application/json"
            else -> "application/octet-stream"
        }
        return try {
            WebResourceResponse(type, if (type.startsWith("text/") || type.endsWith("json")) "utf-8" else null, context.assets.open("mascot/$name"))
        } catch (_: Throwable) {
            WebResourceResponse("text/plain", "utf-8", 404, "Not Found", emptyMap(), "".byteInputStream())
        }
    }

    override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean = true

    companion object {
        const val HOST = "alma-mascot.local"
    }
}

/** How long her page outlives the last look at her. */
internal var mascotPatienceMs = 60_000L

@SuppressLint("SetJavaScriptEnabled")
@Composable
fun MascotView(
    mood: MascotMood, pulse: Int, modifier: Modifier = Modifier,
    /** A circle the page clips itself to, in its own coordinates (dp): a
     *  WebView ignores Compose's clips, so the disc's rim is cut in CSS. */
    clip: Triple<Float, Float, Float>? = null,
    /** Visual effects off: she holds still between changes of mood instead
     *  of drawing a frame every display refresh while she is on screen. */
    still: Boolean = false,
) {
    val layerActive = me.yetone.alma.design.LocalLayerActive.current
    val lifecycleOwner = LocalLifecycleOwner.current
    var resumed by remember(lifecycleOwner) {
        mutableStateOf(lifecycleOwner.lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED))
    }
    DisposableEffect(lifecycleOwner) {
        val observer = LifecycleEventObserver { _, event ->
            when (event) {
                Lifecycle.Event.ON_RESUME -> resumed = true
                Lifecycle.Event.ON_PAUSE -> resumed = false
                else -> Unit
            }
        }
        lifecycleOwner.lifecycle.addObserver(observer)
        onDispose { lifecycleOwner.lifecycle.removeObserver(observer) }
    }
    val paused = !layerActive || !resumed

    // Her page waits for the first frame of the screen she is on: making a
    // WebView starts the whole web engine on the main thread, a third of the
    // app's first frame. Until the page has drawn her, her picture stands
    // there. Under another page she waits until she is uncovered (a
    // notification opens straight into a chat), and then for the slide.
    //
    // A page nobody sees still has a web process behind it. A minute under
    // another page and hers goes, the process with the last of them; her
    // picture is there on the way back (postmortem/534). Not with the app in
    // the background: nothing is composed there, so the page would only be
    // thrown away and made again the moment you return.
    var wanted by remember { mutableStateOf(false) }
    var covered by remember { mutableStateOf(!layerActive) }
    val context = androidx.compose.ui.platform.LocalContext.current
    LaunchedEffect(layerActive, resumed) {
        if (!resumed) return@LaunchedEffect
        if (!layerActive) {
            if (!wanted) return@LaunchedEffect
            delay(mascotPatienceMs)
            covered = true
            wanted = false
        } else if (!wanted) {
            androidx.compose.runtime.withFrameNanos { }
            if (covered) delay(500)
            WebEngine.start(context)
            wanted = true
        }
    }

    // What the page was last told, so a recomposition sends only changes.
    // Bumped when the renderer dies: a fresh WebView replaces the dead one.
    var generation by remember { mutableIntStateOf(0) }
    key(generation) {
    var drawn by remember(wanted) { mutableStateOf(false) }
    Box(modifier) {
    if (!drawn) MascotStill(clip, Modifier.matchParentSize())
    // [0]=mood, [1]=pulse, [2]=still, [3]=paused, [4]=lastPulseMs
    val sent = remember { arrayOf<Any?>(null, pulse, still, paused, 0L) }
    if (wanted && WebEngine.ready) AndroidView(
        modifier = Modifier.matchParentSize(),
        factory = { ctx ->
            WebView(ctx).apply {
                setBackgroundColor(AColor.TRANSPARENT)
                isVerticalScrollBarEnabled = false
                isHorizontalScrollBarEnabled = false
                overScrollMode = WebView.OVER_SCROLL_NEVER
                isClickable = false
                isFocusable = false
                importantForAccessibility = android.view.View.IMPORTANT_FOR_ACCESSIBILITY_NO
                settings.javaScriptEnabled = true
                settings.allowFileAccess = false
                settings.allowContentAccess = false
                webViewClient = MascotClient(ctx, { sent[0] as? MascotMood }, { sent[2] == true }, { sent[3] == true }, { generation++ })
                // The page names itself "drawn" once she is on its canvas;
                // the picture goes when that frame is the one on screen.
                webChromeClient = object : android.webkit.WebChromeClient() {
                    override fun onReceivedTitle(view: WebView, title: String?) {
                        if (title != "drawn") return
                        view.postVisualStateCallback(0, object : WebView.VisualStateCallback() {
                            override fun onComplete(requestId: Long) { drawn = true }
                        })
                    }
                }
                // Each time she is put back on screen (a list row reused, a
                // page popped back to), make sure her frame loop runs: the
                // WebView can leave requestAnimationFrame stopped after it
                // leaves and rejoins a window.
                addOnAttachStateChangeListener(object : android.view.View.OnAttachStateChangeListener {
                    override fun onViewAttachedToWindow(v: android.view.View) {
                        if (sent[3] != true) {
                            (v as WebView).evaluateJavascript("window.alma&&window.alma.kick&&window.alma.kick()", null)
                        }
                    }
                    override fun onViewDetachedFromWindow(v: android.view.View) {}
                })
                // Taps go to the badge, not the page.
                setOnTouchListener { _, _ -> false }
                val c = clip?.let { "&clip=${it.first},${it.second},${it.third}" } ?: ""
                loadUrl("https://${MascotClient.HOST}/index.html?embed&bust$c" + (if (still) "&still" else ""))
            }
        },
        update = { web ->
            if (sent[3] != paused) {
                sent[3] = paused
                val kick = if (!paused) ";window.alma&&window.alma.kick&&window.alma.kick()" else ""
                web.evaluateJavascript("window.__paused=$paused;window.alma&&window.alma.setPaused&&window.alma.setPaused($paused)$kick", null)
            }
            if (sent[2] != still) {
                sent[2] = still
                web.evaluateJavascript("window.__still=$still;window.alma&&window.alma.still($still)", null)
            }
            if (sent[0] != mood) {
                sent[0] = mood
                // Kept on window too: the page may still be loading its art,
                // and picks the mood up when it is ready.
                web.evaluateJavascript("window.__mood='${mood.raw}';window.alma&&window.alma.setMood('${mood.raw}')", null)
            }
            if (sent[1] != pulse) {
                sent[1] = pulse
                val nowMs = android.os.SystemClock.uptimeMillis()
                val lastMs = sent[4] as Long
                if (!paused && nowMs - lastMs >= 140L) {
                    sent[4] = nowMs
                    web.evaluateJavascript("window.alma&&window.alma.pulse()", null)
                }
            }
        },
        onRelease = { it.destroy() },
    )
    }
    }
}

/** Her page's first frame as a picture (`still.mjs` renders it from the page itself). */
@Composable
private fun MascotStill(clip: Triple<Float, Float, Float>?, modifier: Modifier) {
    val resources = androidx.compose.ui.platform.LocalContext.current.resources
    val image = remember { MascotPicture.get(resources) }
    Spacer(
        modifier.testTag("mascot-picture").drawWithCache {
            // Cut by the disc the way the page cuts itself: radius, centre x, centre y.
            val shader = ImageShader(image)
            shader.setLocalMatrix(android.graphics.Matrix().apply { setScale(size.width / image.width, size.height / image.height) })
            val brush = ShaderBrush(shader)
            onDrawBehind {
                if (clip == null) drawRect(brush)
                else drawCircle(brush, clip.first.dp.toPx(), Offset(clip.second.dp.toPx(), clip.third.dp.toPx()))
            }
        },
    )
}

/** Her picture, read off the main thread at launch when the home that shows her opens first. */
object MascotPicture {
    private var kept: java.lang.ref.SoftReference<ImageBitmap>? = null

    @Synchronized
    fun get(resources: android.content.res.Resources): ImageBitmap = kept?.get()
        ?: android.graphics.BitmapFactory.decodeResource(resources, me.yetone.alma.R.drawable.mascot_still).asImageBitmap()
            .also { kept = java.lang.ref.SoftReference(it) }
}

/**
 * The web engine's start, off the main thread where the phone's WebView can
 * (the rest comes in pieces between frames). The first WebView made without
 * it does all of it at once, on the main thread.
 */
internal object WebEngine {
    /** A WebView can be made now without starting the engine under it. */
    var ready by me.yetone.alma.support.sharedStateOf(false)
        private set
    private var asked = false

    fun start(context: Context) {
        if (asked) return
        asked = true
        try {
            val worker = java.util.concurrent.Executor { Thread(it, "web-engine").start() }
            WebViewCompat.startUpWebView(
                context.applicationContext,
                WebViewStartUpConfig.Builder(worker).build(),
                object : WebViewOutcomeReceiver<WebViewStartUpResult, WebViewStartupException> {
                    override fun onResult(result: WebViewStartUpResult) { ready = true }
                    // Then the WebView starts it, as it did before.
                    override fun onError(error: WebViewStartupException) { ready = true }
                },
            )
        } catch (_: Throwable) {
            ready = true
        }
    }
}

/**
 * Alma at the top of her conversation, the way a chat shows who you are
 * talking to: her face, standing on the page. She acts out what is going
 * on (listening while you type, thinking while the computer works, talking
 * while the reply streams in, pleased when it is done).
 *
 * [model] is null while the conversation is still being opened; [title]
 * replaces her name in what TalkBack reads (the Routines page).
 */
@Composable
fun MascotBadge(
    model: ThreadModel?,
    title: String? = null,
    /** 72 over her conversation; small in the list's Alma row, where she
     *  acts out the same conversation. */
    size: androidx.compose.ui.unit.Dp = 96.dp,
    /** A double tap on her ("拍一拍"): she reacts, and this runs. */
    onPat: (() -> Unit)? = null,
    /** A long press on her: her conversation's menu (AlmaThreadMenu). */
    onLongPress: (() -> Unit)? = null,
) {
    val app = me.yetone.alma.app.LocalApp.current
    /**
     * A feeling she is showing for a moment: from what you just said, from
     * what she is saying, or from how the turn ended.
     */
    var flash by remember { mutableStateOf<MascotMood?>(null) }
    /**
     * A mood a reply left her in (sleepy, in tears, in love…): it stays
     * until you do something, rather than flashing for two seconds.
     */
    var linger by remember { mutableStateOf<MascotMood?>(null) }
    /** Bumped per [show], so a newer feeling restarts the timer. */
    var flashSeq by remember { mutableIntStateOf(0) }
    var flashFor by remember { mutableLongStateOf(0L) }
    /** Text arrived in the last moment (a pause in the stream is thinking). */
    var talking by remember { mutableStateOf(false) }
    /** The current turn has run a while with tools: she is hard at work. */
    var longRun by remember { mutableStateOf(false) }
    /** Nothing has happened for a while: she settles in. */
    var lazing by remember { mutableStateOf(false) }

    fun show(feeling: MascotMood, seconds: Double) {
        flash = feeling
        flashFor = (seconds * 1000).toLong()
        flashSeq++
    }
    LaunchedEffect(flashSeq) {
        if (flashSeq == 0) return@LaunchedEffect
        delay(flashFor)
        flash = null
    }

    val lastReply = model?.shown?.lastOrNull()?.takeIf { it.role == MessageRole.Assistant }
    fun replyText(): String = lastReply?.parts?.filter { it.kind == PartKind.Text }?.joinToString("\n") { it.text } ?: ""
    val awaitingApproval = model?.isGenerating == true &&
        (lastReply?.parts?.any { it.kind == PartKind.Tool && it.state == "approval-requested" } ?: false)

    val tick = model?.streamTick ?: 0
    var lastFeelScanMs by remember(model) { mutableLongStateOf(0L) }
    LaunchedEffect(model, tick) {
        val m = model
        val lastIsText = lastReply?.parts?.lastOrNull()?.kind == PartKind.Text
        if (m == null || !m.isGenerating || !lastIsText) {
            talking = false
            lastFeelScanMs = 0L
            return@LaunchedEffect
        }
        talking = true
        // What she is saying shows on her face while she says it (throttled ~1 Hz).
        val nowMs = android.os.SystemClock.uptimeMillis()
        if (nowMs - lastFeelScanMs >= 1000L) {
            lastFeelScanMs = nowMs
            MascotCue.feeling(replyText().takeLast(160))?.let { show(it, 3.0) }
        }
        delay(700)
        talking = false
    }
    val sendTick = model?.sendTick ?: 0
    LaunchedEffect(model, sendTick) {
        // What you just said: praise makes her shy, a snap makes her cross.
        linger = null
        val m = model ?: return@LaunchedEffect
        if (m.sendTick <= 0) return@LaunchedEffect
        val text = m.messages.lastOrNull { it.role == MessageRole.User }?.plainText ?: return@LaunchedEffect
        val f = MascotCue.feeling(text) ?: return@LaunchedEffect
        show(if (f == MascotMood.Happy) MascotMood.Shy else f, 2.6)
    }
    val generating = model?.isGenerating == true
    LaunchedEffect(model, generating) {
        // A turn that keeps going with tools is work, not a pause to think.
        longRun = false
        if (!generating) return@LaunchedEffect
        delay(8000)
        if (model?.shown?.lastOrNull()?.takeIf { it.role == MessageRole.Assistant }?.parts?.any { it.kind == PartKind.Tool } == true) longRun = true
    }
    val focused = model?.composerFocused == true
    LaunchedEffect(focused) { if (focused) linger = null }
    LaunchedEffect(app?.connectionGeneration) { AlmaVitalsModel.watch(app?.api) }
    LaunchedEffect(tick, sendTick, focused, generating) {
        lazing = false
        delay(75_000)
        lazing = true
    }
    LaunchedEffect(model) {
        val m = model ?: return@LaunchedEffect
        val scope = this
        var was = m.isGenerating
        snapshotFlow { m.isGenerating }.collect { now ->
            if (now) linger = null
            if (was && !now) {
                // A turn can tire her or change her mood: look again.
                scope.launch { AlmaVitalsModel.refresh(app?.api) }
                val last = m.messages.lastOrNull()
                if (m.lastError != null) {
                    show(MascotMood.Embarrassed, 3.0)
                } else if (last != null && last.role == MessageRole.Assistant && last.parts.any { it.kind == PartKind.Text }) {
                    // How the reply ends is how she feels about it; a plain good answer
                    // is a smile, unless she is really tired or low right now.
                    val text = last.parts.filter { it.kind == PartKind.Text }.joinToString("\n") { it.text }
                    val f = MascotCue.feeling(text.takeLast(240))
                        ?: (if (AlmaVitalsModel.vitals?.face == null) MascotMood.Happy else null)
                    if (f != null) { if (f in MascotMood.lingering) linger = f else show(f, 2.4) }
                }
            }
            was = now
        }
    }

    val target = when {
        model == null || title != null -> MascotMood.Idle
        // Waiting on you to approve something on the computer is nerve-racking.
        awaitingApproval -> MascotMood.Nervous
        flash != null -> flash!!
        model.isGenerating -> if (talking) MascotMood.Speak else if (longRun) MascotMood.Busy else MascotMood.Think
        model.composerFocused -> MascotMood.Listen
        // Between turns her face is how she actually is on the computer (tired
        // after a long night, sad, in love…), set by the fatigue and emotion
        // systems. That outranks a mood guessed from the words of her last
        // reply, or two faces of her on screen would disagree.
        AlmaVitalsModel.vitals?.face != null -> AlmaVitalsModel.vitals!!.face!!
        linger != null -> linger!!
        lazing -> MascotMood.Relaxed
        else -> MascotMood.Idle
    }
    val tag = title ?: when (target) {
        MascotMood.Listen -> "Listening"
        MascotMood.Think -> "Thinking…"
        MascotMood.Busy -> "Working…"
        MascotMood.Nervous -> if (awaitingApproval) "Needs your OK" else "Alma"
        else -> "Alma"
    }

    // In a soft gray disc, like a contact's photo: gray so her white line
    // art never runs into a white page, flat (no shadow), and a touch
    // smaller than the disc so her hair has room. Big on the home page she
    // gets air around her head (90/96 of the disc, shoulders on its rim); a
    // list-row avatar stays a close crop. Her face says what is going on;
    // the words are for TalkBack.
    val disc = Theme.Personal.mascotDisc
    val fig = if (size >= 56.dp) size * (90f / 96f) else size * 0.98f
    val top = (size - fig) + size * 0.042f
    val pat: (() -> Unit)? = if (onPat != null && model != null) {
        {
            me.yetone.alma.support.Haptics.impact(me.yetone.alma.support.Haptics.Impact.Soft)
            linger = null
            show(MascotMood.Shy, 2.2)
            onPat()
        }
    } else null
    val latestPat by rememberUpdatedState(pat)
    val latestLongPress by rememberUpdatedState(onLongPress)
    val patMod = if (pat == null && onLongPress == null) Modifier else Modifier.pointerInput(pat != null, onLongPress != null) {
        detectTapGestures(
            onDoubleTap = if (pat != null) { _ -> latestPat?.invoke() } else null,
            onLongPress = if (onLongPress != null) { _ ->
                me.yetone.alma.support.Haptics.impact(me.yetone.alma.support.Haptics.Impact.Medium)
                latestLongPress?.invoke()
            } else null,
        )
    }
    Box(
        Modifier.size(size).then(patMod).clearAndSetSemantics {
            contentDescription = tag
            val actions = listOfNotNull(
                pat?.let { p -> androidx.compose.ui.semantics.CustomAccessibilityAction(me.yetone.alma.support.L10n.tr("Pat")) { p(); true } },
                onLongPress?.let { l -> androidx.compose.ui.semantics.CustomAccessibilityAction(me.yetone.alma.support.L10n.tr("More")) { l(); true } },
            )
            if (actions.isNotEmpty()) customActions = actions
        },
    ) {
        Box(Modifier.matchParentSize().background(disc, CircleShape))
        val face: @Composable () -> Unit = {
            MascotView(
                target, tick,
                Modifier.align(Alignment.TopCenter).offset(y = top).size(fig),
                // The disc, in the figure's coordinates: her shoulders end on its rim.
                clip = Triple(size.value / 2, fig.value / 2, size.value / 2 - top.value),
                still = me.yetone.alma.design.plainEffects,
            )
        }
        // A picture chosen for her stands in her place, as every other bot's
        // does: a dot on its rim says she is at work (#387).
        val picture = app?.bots?.defaultPicture
        if (picture != null) {
            BotPictureCircle(picture, size, if (model?.isGenerating == true) BotMood.THINKING else BotMood.IDLE, face = face)
        } else {
            face()
        }
        Box(
            Modifier.matchParentSize()
                // Taps go to whatever she stands in, not into the WebView:
                // seen here, never consumed.
                .pointerInput(Unit) { awaitPointerEventScope { while (true) awaitPointerEvent(androidx.compose.ui.input.pointer.PointerEventPass.Initial) } },
        )
    }
}
