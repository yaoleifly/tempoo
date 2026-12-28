// Images that live on the Mac: fetched through the backend so gallery-cache
// URLs resolve over the tunnel, with a small in-memory cache of decoded
// pictures over the bytes AlmaApi keeps on disk (DiskCache).
// Port of Support/RemoteImage.swift.

package me.yetone.alma.support

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.drawable.AnimatedImageDrawable
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.onClick
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.withContext
import me.yetone.alma.agents.LocalHerdrComputer
import me.yetone.alma.app.ConnectionStatus
import me.yetone.alma.app.LocalApp
import me.yetone.alma.chat.LocalLightbox
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.Theme
import me.yetone.alma.design.pressable
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.ApiError
import kotlin.math.ceil
import java.io.File

/**
 * Main-thread image cache (Swift: `@MainActor final class ImageCache`).
 *
 * Images in chats are kept at the size they are drawn, not as sent: a Mac
 * screenshot decodes to 30 MB, and an agent's session holds dozens. Sixty
 * of them at full size took a phone past its memory limit with a few
 * sessions open. The full picture is decoded only for the viewer
 * ([fullImage]), which lets go of it when it closes.
 */
object ImageCache {
    /** Longest side of a chat image, in pixels, at the least: a full-width
     *  bubble on a 3x phone. A wide picture gets more ([chatPixels]). */
    const val DISPLAY_PIXELS = 1600
    /** The tallest a chat image is drawn, in dp ([RemoteImage]'s default). */
    const val DISPLAY_HEIGHT = 260
    /** Width to height of the narrowest a chat image is drawn: a longer one
     *  (a scrolled page) shows its top, not a thread of a few dp. */
    const val NARROWEST = 0.4f

    sealed interface LoadOutcome {
        data class Loaded(val bitmap: Bitmap) : LoadOutcome
        data object Retryable : LoadOutcome
        data object NotFound : LoadOutcome
        data object Permanent : LoadOutcome
    }

    private val lock = Any()
    private val fetchScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val images = object : android.util.LruCache<String, Bitmap>(
        minOf(96 shl 20, (Runtime.getRuntime().maxMemory() / 4).toInt()),
    ) {
        override fun sizeOf(key: String, value: Bitmap) = value.allocationByteCount
    }
    private val inflight = HashMap<String, Deferred<LoadOutcome>>()
    private val whole = SharedFetch<ByteArray>(fetchScope)
    private val lastScopeForUrl = HashMap<String, String>()
    private var memoryWatch: android.content.ComponentCallbacks2? = null

    fun cacheKey(url: String, scope: String?): String =
        if (scope.isNullOrEmpty()) url else "$scope\n$url"

    /** Call from composition coroutines; shared fetches run on [fetchScope] so
     *  cancelling one row never poisons another row awaiting the same URL. */
    suspend fun image(url: String, api: AlmaApi?): Bitmap? =
        (load(url, api) as? LoadOutcome.Loaded)?.bitmap

    suspend fun load(url: String, api: AlmaApi?): LoadOutcome {
        val scope = api?.scope
        val key = cacheKey(url, scope)
        images.get(key)?.let { return LoadOutcome.Loaded(it) }
        if (api == null) return LoadOutcome.Retryable
        watchMemory()
        val deferred = synchronized(lock) {
            images.get(key)?.let { return LoadOutcome.Loaded(it) }
            inflight[key] ?: fetchScope.async {
                val outcome = try {
                    val screen = screenPixels()
                    val data = api.chatImageData(url, screen.second)
                    val bmp = withContext(Dispatchers.Default) { decode(data, screen) }
                    if (bmp != null) LoadOutcome.Loaded(bmp)
                    else {
                        Log.app.info("image decode failed for $url (${data.size} bytes)")
                        withContext(Dispatchers.IO) { api.forgetImage(url) }
                        LoadOutcome.Retryable
                    }
                } catch (e: kotlinx.coroutines.CancellationException) {
                    throw e
                } catch (e: ApiError) {
                    Log.app.info("image load HTTP ${e.status} for $url: ${e.message}")
                    when {
                        e.status == 404 -> LoadOutcome.NotFound
                        e.status in 400..499 && e.status != 408 && e.status != 429 -> LoadOutcome.Permanent
                        else -> LoadOutcome.Retryable
                    }
                } catch (e: Throwable) {
                    Log.app.info("image load failed for $url: ${e.message}")
                    LoadOutcome.Retryable
                }
                if (outcome is LoadOutcome.Loaded) {
                    images.put(key, outcome.bitmap)
                    if (!scope.isNullOrEmpty()) synchronized(lock) { lastScopeForUrl[url] = scope }
                }
                outcome
            }.also { d ->
                inflight[key] = d
                d.invokeOnCompletion { synchronized(lock) { if (inflight[key] === d) inflight.remove(key) } }
            }
        }
        return deferred.await()
    }

    /** What was sent. A photo waiting to be sent has it in its own address and
     *  opens without a computer: its chip is far too small to stand in for it. */
    private suspend fun bytes(url: String, api: AlmaApi?, file: File?): ByteArray? =
        file?.let { withContext(Dispatchers.IO) { runCatching { it.readBytes() }.getOrNull() } }
        ?: if (url.startsWith("data:")) withContext(Dispatchers.Default) { java.util.Base64.getDecoder().decode(url.substringAfter(',')) }
        // The page and the look whether it moves ask at the same moment.
        else api?.let { whole.of(cacheKey(url, it.scope)) { it.imageData(url) } }

    /** The picture as sent, for the full-screen viewer and saving. Not kept decoded; its bytes come from the disk cache when the chat showed it. */
    suspend fun fullImage(url: String, api: AlmaApi?, file: File? = null): Bitmap? {
        return try {
            val data = bytes(url, api, file) ?: return null
            withContext(Dispatchers.Default) { decode(data, null) }
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (_: Throwable) {
            null
        }
    }

    /** The picture as one that plays, when it is a GIF or a WebP that moves. */
    suspend fun moving(url: String, api: AlmaApi?, file: File? = null): AnimatedImageDrawable? =
        try {
            bytes(url, api, file)?.let { movingPicture(it) }
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (_: Throwable) {
            null
        }

    /**
     * A page of the full-screen viewer: the picture with the pixels a [boxW] x
     * [boxH] page shows of it at [zoom] times its fitted size, never more than
     * it has. [have] is what the page shows already; null when that will do.
     * Not kept. A Mac screenshot is 30 MB as sent and 3 MB as a phone held
     * upright fits it, and the viewer holds three pages. [file]: the phone's
     * own copy of it, where there is one.
     */
    suspend fun page(url: String, api: AlmaApi?, boxW: Int, boxH: Int, zoom: Float = 1f, have: Bitmap? = null, file: File? = null): Bitmap? {
        if (boxW <= 0 || boxH <= 0) return null
        if (have != null && fits(have.width, have.height, boxW, boxH) * zoom <= 1.02f) {
            // The chat's copy, larger than the page and smoothed as it is drawn:
            // at the page's own size it is as sharp as the screen.
            val long = maxOf(have.width, have.height)
            val target = ceil(long * fits(have.width, have.height, boxW, boxH)).toInt()
            if (zoom > 1f || have.config == Bitmap.Config.HARDWARE || target >= long * 0.98f) return null
            return withContext(Dispatchers.Default) { runCatching { onGpu(shrink(have, target, keep = true)) }.getOrNull() }
        }
        return try {
            val data = bytes(url, api, file) ?: return null
            withContext(Dispatchers.Default) { decodePage(data, boxW, boxH, zoom, have) }
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (_: Throwable) {
            null
        }
    }

    /** How much a [w] x [h] picture grows to fit the box. */
    private fun fits(w: Int, h: Int, boxW: Int, boxH: Int): Float =
        if (w <= 0 || h <= 0) 1f else minOf(boxW / w.toFloat(), boxH / h.toFloat())

    /** The most a canvas draws in one piece is 100 MB; past it Android throws. */
    private const val PAGE_BYTES = 96L shl 20

    /** What of a [w] x [h] picture is skipped as it is decoded for a page zoomed
     *  in to [target] pixels on its longest side: nothing that would be seen,
     *  but for a picture too big to be drawn at all. */
    internal fun pageSample(w: Int, h: Int, target: Int): Int {
        var s = 1
        while (maxOf(w, h) / (s * 2) >= target || w.toLong() * h * 4 / (s.toLong() * s) > PAGE_BYTES) s *= 2
        return s
    }

    internal fun decodePage(data: ByteArray, boxW: Int, boxH: Int, zoom: Float, have: Bitmap?): Bitmap? {
        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(data, 0, data.size, bounds)
        val turn = Turn.of(data)
        val w = if (turn.onItsSide) bounds.outHeight else bounds.outWidth
        val h = if (turn.onItsSide) bounds.outWidth else bounds.outHeight
        if (w <= 0 || h <= 0) return null
        val long = maxOf(w, h)
        if (have != null && long <= maxOf(have.width, have.height)) return null
        val target = minOf(long, ceil(long * fits(w, h, boxW, boxH) * zoom).toInt().coerceAtLeast(1))
        // One copy, the GPU's, put there from this thread rather than by the
        // frame that first draws it; a plain one where the GPU won't have it.
        if (zoom > 1f || target == long) {
            val s = pageSample(w, h, target)
            fun at(config: Bitmap.Config) = BitmapFactory.decodeByteArray(
                data, 0, data.size, BitmapFactory.Options().apply { inSampleSize = s; inPreferredConfig = config },
            )
            if (turn != Turn.None) return at(Bitmap.Config.ARGB_8888)?.let { onGpu(turn.upright(it)) }
            return runCatching { at(Bitmap.Config.HARDWARE) }.getOrNull() ?: at(Bitmap.Config.ARGB_8888)
        }
        val opts = BitmapFactory.Options().apply { inSampleSize = sampleSize(long, target, isJpeg(data)) }
        val soft = shrink(BitmapFactory.decodeByteArray(data, 0, data.size, opts) ?: return null, target)
        return onGpu(turn.upright(soft))
    }

    private fun onGpu(soft: Bitmap): Bitmap {
        val hard = runCatching { soft.copy(Bitmap.Config.HARDWARE, false) }.getOrNull() ?: return soft
        soft.recycle()
        return hard
    }

    /** Synchronous peek, so a re-composed row shows a cached image without a placeholder frame. */
    /** Pictures a computer said it doesn't have, asked for once a run. */
    private val missing = HashSet<String>()

    fun isMissing(url: String, api: AlmaApi?): Boolean = synchronized(missing) { cacheKey(url, api?.scope) in missing }

    fun noteMissing(url: String, api: AlmaApi?) { synchronized(missing) { missing += cacheKey(url, api?.scope) } }

    fun cached(url: String, scope: String? = null): Bitmap? {
        images.get(cacheKey(url, scope))?.let { return it }
        if (scope == null) {
            val last = synchronized(lock) { lastScopeForUrl[url] }
            if (last != null) return images.get(cacheKey(url, last))
        }
        return null
    }

    /** The screen's longest side and the tallest chat image, in pixels. */
    private fun screenPixels(): Pair<Int, Int> {
        val m = try { Platform.context.resources.displayMetrics } catch (_: Throwable) { null }
            ?: android.content.res.Resources.getSystem().displayMetrics
        return Pair(maxOf(m.widthPixels, m.heightPixels), (DISPLAY_HEIGHT * m.density).toInt())
    }

    /**
     * Longest side to keep of a w x h picture: as many pixels as it can be
     * drawn with — up to `tall` high and the screen's width — never fewer
     * than `floor`, never more than it has. Port of Swift `chatPixels`.
     */
    fun chatPixels(w: Int, h: Int, floor: Int, screenLong: Int, tall: Int): Int {
        if (w <= 0 || h <= 0) return floor
        val drawn = when {
            w > h -> minOf(screenLong, (tall.toLong() * w / h).toInt())
            // Drawn cropped, as wide as that; a texture any phone can hold.
            w < h * NARROWEST -> minOf(4096, (tall * NARROWEST * h / w).toInt())
            else -> tall
        }
        return minOf(maxOf(floor, drawn), maxOf(w, h))
    }

    /** Power-of-two decode subsampling that still leaves twice `target` to
     *  filter down from; [averaged]: a JPEG, which is halved by averaging as it
     *  is unpacked where the others skip pixels, leaves just enough. A camera's
     *  photo took 48 MB on its way to a bubble, and twice the time. */
    fun sampleSize(long: Int, target: Int, averaged: Boolean = false): Int {
        val least = if (averaged) target else target * 2
        var s = 1
        while (long / (s * 2) >= least) s *= 2
        return s
    }

    internal fun isJpeg(data: ByteArray) = data.size > 3 && data[0] == 0xFF.toByte() && data[1] == 0xD8.toByte()

    /**
     * Decoded off the main thread at the size it's shown (null `screen`: as
     * sent, for the viewer). Drawing a 3000 px screenshot into a ~950 px
     * bubble left the shrinking to the GPU's bilinear sampler, which skips
     * texels past 2x: text came out grainy ("docs" read as "dacs"). Here it's
     * halved with filtering until it fits, and mipmapped for whatever the
     * draw still shrinks.
     */
    internal fun decode(data: ByteArray, screen: Pair<Int, Int>?): Bitmap? {
        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(data, 0, data.size, bounds)
        val turn = Turn.of(data)
        val w = if (turn.onItsSide) bounds.outHeight else bounds.outWidth
        val h = if (turn.onItsSide) bounds.outWidth else bounds.outHeight
        if (screen == null || w <= 0 || h <= 0) return BitmapFactory.decodeByteArray(data, 0, data.size)?.let(turn::upright)
        val target = chatPixels(w, h, DISPLAY_PIXELS, screen.first, screen.second)
        val opts = BitmapFactory.Options().apply { inSampleSize = sampleSize(maxOf(w, h), target, isJpeg(data)) }
        val bmp = turn.upright(shrink(BitmapFactory.decodeByteArray(data, 0, data.size, opts) ?: return null, target))
        bmp.setHasMipMap(true)
        return bmp
    }

    /** Halved with filtering until its longest side is [target]; [keep]: [from] is someone else's too. */
    internal fun shrink(from: Bitmap, target: Int, keep: Boolean = false): Bitmap {
        var bmp = from
        while (true) {
            val long = maxOf(bmp.width, bmp.height)
            if (long <= target) return bmp
            val f = maxOf(0.5, target.toDouble() / long)
            val next = Bitmap.createScaledBitmap(
                bmp,
                maxOf(1, Math.round(bmp.width * f).toInt()),
                maxOf(1, Math.round(bmp.height * f).toInt()),
                true,
            )
            if (next !== bmp && !(keep && bmp === from)) bmp.recycle()
            bmp = next
        }
    }

    /** Let go of the chat's pictures when the system runs short. */
    private fun watchMemory() {
        if (memoryWatch != null) return
        val watch = object : android.content.ComponentCallbacks2 {
            override fun onTrimMemory(level: Int) {
                if (level >= android.content.ComponentCallbacks2.TRIM_MEMORY_RUNNING_LOW) {
                    images.evictAll()
                    synchronized(lock) { lastScopeForUrl.clear() }
                }
            }
            override fun onConfigurationChanged(newConfig: android.content.res.Configuration) {}
            @Deprecated("Deprecated in Java")
            override fun onLowMemory() {
                images.evictAll()
                synchronized(lock) { lastScopeForUrl.clear() }
            }
        }
        try {
            Platform.context.registerComponentCallbacks(watch)
            memoryWatch = watch
        } catch (_: Throwable) {}
    }
}

/** How a photo is turned to stand upright. A camera writes the pixels as its
 *  sensor has them and says the rest in the file, which BitmapFactory leaves
 *  to whoever asked: a photo held upright lay on its side. */
internal enum class Turn(/** The number a JPEG has for it. */ val said: Int, val degrees: Float, val mirrored: Boolean) {
    None(1, 0f, false), Mirror(2, 0f, true), Half(3, 180f, false), HalfMirror(4, 180f, true),
    LeftMirror(5, 270f, true), Right(6, 90f, false), RightMirror(7, 90f, true), Left(8, 270f, false);

    val onItsSide get() = degrees == 90f || degrees == 270f

    fun upright(from: Bitmap): Bitmap {
        if (this == None) return from
        val m = android.graphics.Matrix()
        if (mirrored) m.postScale(-1f, 1f)
        m.postRotate(degrees)
        val to = Bitmap.createBitmap(from, 0, 0, from.width, from.height, m, true)
        if (to !== from) from.recycle()
        return to
    }

    companion object {
        /** Only a JPEG says so here: the others' decoders turn the picture themselves. */
        fun of(data: ByteArray): Turn {
            if (!ImageCache.isJpeg(data)) return None
            val said = runCatching {
                android.media.ExifInterface(data.inputStream()).getAttributeInt(android.media.ExifInterface.TAG_ORIENTATION, 1)
            }.getOrDefault(1)
            return entries.firstOrNull { it.said == said } ?: None
        }
    }
}

private val RETRY_DELAYS_MS = longArrayOf(600L, 1500L, 3000L)

/**
 * Called by a row that has just become taller by itself, before the frame it
 * grew in is measured: a chat resting on its end goes on resting there
 * (postmortem/742). The same lambda each time, or every row composes again.
 */
val LocalKeepsEnd = staticCompositionLocalOf<(() -> Unit)?> { null }

@Composable
fun RemoteImage(url: String, maxHeight: Dp = 260.dp, parts: List<String> = emptyList()) {
    val app = LocalApp.current
    val lightbox = LocalLightbox.current
    val computer = LocalHerdrComputer.current
    val resolvedApi = app?.api(computer)
    val resolvedScope = resolvedApi?.scope ?: computer ?: app?.pairing?.id
    val hasApi = resolvedApi != null
    val linkSignal = if (computer != null) {
        "$computer:$hasApi:${app?.agents(computer)?.connected == true}"
    } else {
        "${app?.connectionGeneration ?: 0}:$hasApi:${app?.status == ConnectionStatus.Online}:${app?.route}"
    }
    var image by remember(resolvedScope, url) { mutableStateOf(ImageCache.cached(url, resolvedScope)) }
    var failed by remember(resolvedScope, url) { mutableStateOf(false) }
    var missing by remember(resolvedScope, url) { mutableStateOf(parts.isNotEmpty() && ImageCache.isMissing(url, resolvedApi)) }
    if (missing) {
        // A cut picture this computer can't put together (MessagePictures.kt).
        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            parts.forEach { key(it) { RemoteImage(it, maxHeight) } }
        }
        return
    }
    var retryTick by remember(resolvedScope, url) { mutableIntStateOf(0) }

    val img = image ?: ImageCache.cached(url, resolvedScope)
    val keepsEnd = LocalKeepsEnd.current
    val shown = remember(resolvedScope, url) { booleanArrayOf(img != null) }
    SideEffect {
        if (img != null && !shown[0]) {
            shown[0] = true
            keepsEnd?.invoke()
        }
    }
    if (img != null) {
        val aspect = img.width.toFloat() / img.height.coerceAtLeast(1)
        val long = aspect < ImageCache.NARROWEST
        Image(
            img.asImageBitmap(),
            contentDescription = null,
            contentScale = if (long) ContentScale.Crop else ContentScale.Fit,
            alignment = if (long) Alignment.TopCenter else Alignment.Center,
            modifier = Modifier
                .heightIn(max = maxHeight)
                .aspectRatio(aspect.coerceAtLeast(ImageCache.NARROWEST), matchHeightConstraintsFirst = true)
                .clip(RoundedCornerShape(14.dp))
                .semantics { contentDescription = "Image"; onClick("Opens full screen") { lightbox?.show(img, url); true } }
                .pressable { lightbox?.show(img, url) },
        )
    } else {
        Box(
            Modifier
                .size(160.dp, 120.dp)
                .clip(RoundedCornerShape(14.dp))
                .background(Theme.Surface.code)
                .then(
                    if (failed) Modifier.clickable(remember { MutableInteractionSource() }, null) {
                        failed = false
                        retryTick += 1
                    } else Modifier,
                )
                .semantics {
                    contentDescription = if (failed) "Image failed to load" else "Loading image"
                    if (failed) onClick("Tap to retry") { failed = false; retryTick += 1; true }
                },
            contentAlignment = Alignment.Center,
        ) {
            if (failed) Sym("photo", 17.dp, Sys.tertiaryLabel) else Spinner()
        }
    }

    LaunchedEffect(linkSignal) {
        if (failed && image == null && resolvedApi != null) {
            failed = false
            retryTick += 1
        }
    }

    LaunchedEffect(resolvedScope, hasApi, url, retryTick) {
        ImageCache.cached(url, resolvedScope)?.let {
            image = it
            failed = false
            return@LaunchedEffect
        }
        val api = resolvedApi
        if (api == null) {
            if (app == null) failed = true
            return@LaunchedEffect
        }
        failed = false
        var attempt = 0
        while (isActive) {
            when (val outcome = ImageCache.load(url, api)) {
                is ImageCache.LoadOutcome.Loaded -> {
                    image = outcome.bitmap
                    failed = false
                    return@LaunchedEffect
                }
                ImageCache.LoadOutcome.Permanent -> {
                    if (parts.isNotEmpty()) { ImageCache.noteMissing(url, api); missing = true }
                    failed = true
                    return@LaunchedEffect
                }
                ImageCache.LoadOutcome.NotFound -> {
                    if (parts.isNotEmpty()) {
                        ImageCache.noteMissing(url, api)
                        missing = true
                        return@LaunchedEffect
                    }
                    if (attempt > 0) {
                        failed = true
                        return@LaunchedEffect
                    }
                    attempt += 1
                    delay(500L)
                }
                ImageCache.LoadOutcome.Retryable -> {
                    if (attempt >= RETRY_DELAYS_MS.size) {
                        failed = true
                        return@LaunchedEffect
                    }
                    val wait = RETRY_DELAYS_MS[attempt]
                    attempt += 1
                    delay(wait)
                }
            }
        }
    }
}
