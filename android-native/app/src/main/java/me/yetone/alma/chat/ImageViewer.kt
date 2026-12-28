// Full-screen image viewer. Pinch and double-tap to zoom, drag to pan
// when zoomed, pull down to dismiss when not, swipe sideways to the
// conversation's other images. Share and Save to Photos
// live in the chrome, which fades out while the reader is zooming.
// Port of Chat/ImageViewer.swift.

package me.yetone.alma.chat

import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.drawable.AnimatedImageDrawable
import android.net.Uri
import android.os.Build
import android.os.Environment
import android.provider.MediaStore
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.AnimationSpec
import androidx.compose.animation.core.animate
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.PointerInputScope
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChanged
import androidx.compose.ui.input.pointer.util.VelocityTracker
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import dev.chrisbanes.haze.hazeSource
import java.io.File
import java.util.UUID
import kotlin.math.abs
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.AlertButton
import me.yetone.alma.design.CoverStatusBar
import me.yetone.alma.design.IosAlert
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.Motion
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.backdropGlass
import me.yetone.alma.design.pressable
import me.yetone.alma.design.semibold
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.ImageCache
import me.yetone.alma.support.PlayingImage

/** Whoever wants to open an image drops it here; ChatView presents it. */
@Stable
class Lightbox {
    data class Item(
        val id: String = UUID.randomUUID().toString(),
        val image: Bitmap,
        val url: String,
        /** Open straight into Annotate & Edit (screenshot runs). */
        val startAnnotating: Boolean = false,
        /** The images a swipe pages through, `url` among them. */
        val urls: List<String> = emptyList(),
        /** The phone's own copy of [url], as sent: a file opened from the computer. */
        val file: File? = null,
    )

    var item: Item? by mutableStateOf(null)
    /** An annotated image on its way to the message being written. */
    var draft: Draft? by mutableStateOf(null)
    class Draft(val result: ImageAnnotation.Result, val id: String = UUID.randomUUID().toString())
    /** The conversation's images in reading order, asked for when one opens. */
    var gallery: () -> List<String> = { emptyList() }

    fun show(image: Bitmap, url: String, annotating: Boolean = false, file: File? = null) {
        Haptics.selection()
        val urls = gallery()
        item = Item(image = image, url = url, startAnnotating = annotating, urls = if (urls.contains(url)) urls else listOf(url), file = file)
    }
}

val LocalLightbox = staticCompositionLocalOf<Lightbox?> { null }

private const val pageGap = 24f

/**
 * UIKit's projected end of a drag: where the finger's current velocity
 * would carry it under normal scroll deceleration (rate 0.998 per ms).
 */
private const val projection = 0.998f / (1 - 0.998f) / 1000f // seconds: ≈ 0.5

@Composable
fun ImageLightboxView(
    item: Lightbox.Item,
    dismiss: () -> Unit,
    /**
     * Annotate & Edit: mark the image up and send it to the AI to change.
     * Offered only where a chat can receive the result.
     */
    onEdit: (suspend (ImageAnnotation.Result) -> Unit)? = null,
    /** The annotator adds to a message being written rather than sending. */
    drafts: Boolean = false,
    /** Where the full pictures come from; the app's own connection unless given. */
    api: me.yetone.alma.networking.AlmaApi? = LocalApp.current?.api(me.yetone.alma.agents.LocalHerdrComputer.current),
) {
    val reduceMotion = LocalReduceMotion.current
    val context = LocalContext.current
    val density = LocalDensity.current
    val scope = rememberCoroutineScope()
    val urls = remember(item.id) { item.urls.ifEmpty { listOf(item.url) } }

    var annotating by remember { mutableStateOf(false) }
    var chromeHidden by remember { mutableStateOf(false) }
    val dragX = remember { Animatable(0f) }
    val dragY = remember { Animatable(0f) }
    var zoomed by remember { mutableStateOf(false) }
    var savedFlash by remember { mutableStateOf(false) }
    var saveError by remember { mutableStateOf<String?>(null) }
    var index by remember(item.id) { mutableIntStateOf(urls.indexOf(item.url).coerceAtLeast(0)) }
    // The pages' pictures, with the pixels they show at rest: the open one
    // and its two neighbours. The chat hands over the open one at the size it
    // is drawn there, which mostly has them already.
    val images = remember(item.id) { mutableStateMapOf(item.url to item.image) }
    /** The open picture with the pixels a zoomed one shows, and its page; let go of once it isn't. */
    var sharp by remember(item.id) { mutableStateOf<Pair<String, Bitmap>?>(null) }
    val zoom = remember(item.id) { Zoom() }
    /** How far the pages have moved under a sideways swipe. */
    val pageOffset = remember { mutableFloatStateOf(0f) }
    val turning = remember { arrayOfNulls<Job>(1) }
    /** What the chrome's glass blurs: the pages. */
    val glass = remember { dev.chrisbanes.haze.HazeState() }
    var room by remember { mutableStateOf(IntSize.Zero) }

    /** Pull distance (px) at which pull-down fade saturates; read in draw/layer phase. */
    val pullMaxPx = with(density) { 260.dp.toPx() }
    fun currentPullProgress(): Float = min(1f, abs(dragY.value) / pullMaxPx)
    val pullingChrome by remember(pullMaxPx) { derivedStateOf { min(1f, abs(dragY.value) / pullMaxPx) > 0.05f } }
    val current: Bitmap? = sharp?.takeIf { it.first == urls[index] }?.second ?: images[urls[index]]
    val gapPx = with(density) { pageGap.dp.toPx() }
    val bouncy: AnimationSpec<Float> = if (reduceMotion) tween(150) else Motion.bouncy()
    val pageSpec: AnimationSpec<Float> = if (reduceMotion) tween(150) else Motion.interactive()

    /** Follows the finger, with resistance past the first and last image. */
    fun pageDrag(x: Float) {
        val edge = (x > 0 && index == 0) || (x < 0 && index == urls.size - 1)
        pageOffset.floatValue = if (edge) x * 0.3f else x
    }

    /** A finger on the pages has them where they are, on their way to rest or not. */
    fun pageHold(): Float {
        turning[0]?.cancel()
        return pageOffset.floatValue
    }

    /** A quarter of the way across, or a flick, turns the page. It is the open
     *  one from then on, on its way in, so the next swipe goes on from it. */
    fun pageEnd(x: Float, projected: Float, velocityX: Float) {
        val width = max(room.width.toFloat(), 1f)
        var dir = 0
        if (x < -width / 4 || projected < -width / 2) dir = 1
        if (x > width / 4 || projected > width / 2) dir = -1
        val turns = dir != 0 && index + dir in urls.indices
        if (turns) {
            Haptics.selection()
            index += dir
            pageOffset.floatValue += dir * (width + gapPx)
        }
        turning[0] = scope.launch {
            animate(pageOffset.floatValue, 0f, velocityX, if (turns) pageSpec else bouncy) { v, _ -> pageOffset.floatValue = v }
        }
    }

    fun copyOf(url: String): File? = item.file.takeIf { url == item.url }

    /** The open picture as sent, to save or share; [shown] where it can't be had. */
    suspend fun whole(url: String, shown: Bitmap): Bitmap = ImageCache.fullImage(url, api, copyOf(url)) ?: shown

    fun save(url: String, shown: Bitmap) {
        scope.launch {
            val result = withContext(Dispatchers.IO) { saveToGallery(context, whole(url, shown)) }
            if (result != null) {
                saveError = result
                Haptics.notify(Haptics.Notify.Error)
                return@launch
            }
            Haptics.notify(Haptics.Notify.Success)
            savedFlash = true
            delay(1600)
            savedFlash = false
        }
    }

    // `.statusBarHidden(chromeHidden)`; light glyphs on the black backdrop otherwise.
    CoverStatusBar(hidden = chromeHidden)
    val open = urls[index]
    // The open picture playing, when it is one that moves.
    var moving by remember { mutableStateOf<Pair<String, AnimatedImageDrawable>?>(null) }
    LaunchedEffect(open) { moving = ImageCache.moving(open, api, copyOf(open))?.let { open to it } }
    val closer = zoom.wanted || annotating
    LaunchedEffect(open, closer, room) {
        if (sharp?.first != open) sharp = null
        if (closer) {
            if (sharp == null) ImageCache.page(open, api, room.width, room.height, ZOOM_MAX, images[open], copyOf(open))?.let { sharp = open to it }
        } else if (sharp != null) {
            // Back at rest first: the change isn't seen there.
            delay(700)
            sharp = null
        }
    }
    LaunchedEffect(index) {
        val near = urls.subList(max(0, index - 1), min(urls.size, index + 2))
        images.keys.filter { it !in near }.forEach(images::remove)
    }
    LaunchedEffect(Unit) { if (item.startAnnotating && onEdit != null) annotating = true }

    me.yetone.alma.design.HidesWhatItCovers { dragY.value == 0f }
    Box(Modifier.fillMaxSize().onSizeChanged { room = it }) {
        Box(
            Modifier.fillMaxSize()
                .drawBehind { drawRect(Color.Black.copy(alpha = 1f - currentPullProgress() * 0.85f)) }
                .clickable(remember { MutableInteractionSource() }, null) { chromeHidden = !chromeHidden },
        )

        AnimatedContent(
            annotating && onEdit != null && current != null,
            transitionSpec = { fadeIn(Motion.snappy()) togetherWith fadeOut(Motion.snappy()) },
            label = "annotate",
        ) { editing ->
            if (editing && onEdit != null && current != null) {
                ImageAnnotateView(
                    current, onCancel = { annotating = false }, onApply = onEdit, drafting = drafts,
                    exact = { sharp?.second ?: ImageCache.page(open, api, room.width, room.height, ZOOM_MAX, images[open], copyOf(open)) },
                )
            } else {
                Box(Modifier.fillMaxSize()) {
                    // The open image with its neighbours on either side, a swipe away.
                    val settle: AnimationSpec<Float> = if (reduceMotion) tween(150) else Motion.settle()
                    Box(
                        Modifier.fillMaxSize().hazeSource(glass).pagesAndZoom(
                            zoom, settle, picture = { images[urls[index]] },
                            onZoomed = { zoomed = it },
                            onDrag = { x, y ->
                                scope.launch(start = CoroutineStart.UNDISPATCHED) { dragX.snapTo(x); dragY.snapTo(y) }
                            },
                            onDragReset = { vx, vy ->
                                scope.launch {
                                    launch { dragX.animateTo(0f, bouncy, initialVelocity = vx * 0.4f) }
                                    dragY.animateTo(0f, bouncy, initialVelocity = vy)
                                }
                            },
                            pages = urls.size > 1, onPageHold = ::pageHold, onPageDrag = ::pageDrag, onPageEnd = ::pageEnd,
                            dismiss = dismiss,
                        ),
                    ) {
                        for (i in max(0, index - 1)..min(urls.size - 1, index + 1)) {
                            androidx.compose.runtime.key(i) {
                                // Where each page is, and the pull on the open one: a move of its layer, no more.
                                Box(
                                    Modifier.fillMaxSize().graphicsLayer {
                                        translationX = ((i - index) * (size.width + gapPx) + pageOffset.floatValue).roundToInt().toFloat()
                                        if (i == index) {
                                            val s = 1f - currentPullProgress() * 0.18f
                                            scaleX = s
                                            scaleY = s
                                            translationX += dragX.value
                                            translationY = dragY.value
                                        }
                                    },
                                    contentAlignment = Alignment.Center,
                                ) {
                                    val image = if (i == index) current else images[urls[i]]
                                    if (image != null) Picture(image, room, zoom.takeIf { i == index }, moving?.takeIf { i == index && it.first == urls[i] }?.second)
                                    else Spinner(color = Color.White)
                                }
                                LaunchedEffect(urls[i], room) {
                                    val u = urls[i]
                                    if (images[u] == null) (if (u == item.url) item.image else ImageCache.cached(u, api?.scope))?.let { images[u] = it }
                                    ImageCache.page(u, api, room.width, room.height, have = images[u], file = copyOf(u))?.let { images[u] = it }
                                }
                            }
                        }
                    }

                    val chromeAlphaState = animateFloatAsState(
                        if (chromeHidden || zoomed || pullingChrome) 0f else 1f,
                        if (pullingChrome) tween(0) else Motion.snappy(),
                        label = "chrome",
                    )
                    val showChrome by remember { derivedStateOf { chromeAlphaState.value > 0f } }
                    if (showChrome) {
                        Chrome(
                            Modifier.graphicsLayer { alpha = chromeAlphaState.value },
                            glass = glass,
                            index = index,
                            count = urls.size,
                            canEdit = onEdit != null && current != null,
                            current = current,
                            savedFlash = savedFlash,
                            onClose = dismiss,
                            onEdit = {
                                Haptics.selection()
                                annotating = true
                            },
                            onShare = { img -> scope.launch { shareImage(context, whole(open, img)) } },
                            onSave = { img -> save(open, img) },
                        )
                    }
                }
            }
        }
    }

    saveError?.let { msg ->
        IosAlert("Couldn't save", msg, listOf(AlertButton("OK", AlertButton.Role.Cancel)), onDismiss = { saveError = null })
    }
}

@Composable
private fun Chrome(
    modifier: Modifier,
    glass: dev.chrisbanes.haze.HazeState,
    index: Int,
    count: Int,
    canEdit: Boolean,
    current: Bitmap?,
    savedFlash: Boolean,
    onClose: () -> Unit,
    onEdit: () -> Unit,
    onShare: (Bitmap) -> Unit,
    onSave: (Bitmap) -> Unit,
) {
    CompositionLocalProvider(LocalDark provides true) {
        Column(modifier.fillMaxSize()) {
            Box(Modifier.fillMaxWidth().statusBarsPadding().padding(horizontal = Theme.Spacing.gutter).padding(top = 4.dp)) {
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                    ChromeGlyph("xmark", "Close", glass, onClose)
                    Spacer(Modifier.weight(1f))
                    Row(horizontalArrangement = androidx.compose.foundation.layout.Arrangement.spacedBy(8.dp)) {
                        if (canEdit) ChromeGlyph("pencil.and.outline", "Annotate and edit", glass, onEdit)
                        if (current != null) {
                            ChromeGlyph("square.and.arrow.up", "Share", glass) { onShare(current) }
                            AnimatedContent(
                                savedFlash,
                                transitionSpec = { fadeIn(Motion.snappy()) togetherWith fadeOut(Motion.snappy()) },
                                label = "save-glyph",
                            ) { flash ->
                                ChromeGlyph(if (flash) "checkmark" else "arrow.down.to.line", "Save", glass) { onSave(current) }
                            }
                        }
                    }
                }
                if (count > 1) {
                    AnimatedContent(
                        index,
                        transitionSpec = { fadeIn(Motion.snappy()) togetherWith fadeOut(Motion.snappy()) },
                        modifier = Modifier.align(Alignment.Center),
                        label = "page-count",
                    ) { i ->
                        Box(
                            Modifier.height(32.dp)
                                .backdropGlass(CircleShape, glass)
                                .padding(horizontal = 12.dp)
                                .semantics { contentDescription = "Image ${i + 1} of $count" },
                            contentAlignment = Alignment.Center,
                        ) {
                            T("${i + 1} / $count", IosFont.footnote.semibold.copy(fontFeatureSettings = "tnum"), Color.White)
                        }
                    }
                }
            }
            Spacer(Modifier.weight(1f))
        }
    }
}

@Composable
private fun ChromeGlyph(symbol: String, description: String, glass: dev.chrisbanes.haze.HazeState, action: () -> Unit) {
    Box(
        Modifier.size(40.dp)
            .backdropGlass(CircleShape, glass)
            .pressable(onClick = action)
            .semantics { contentDescription = description },
        contentAlignment = Alignment.Center,
    ) {
        Sym(symbol, IosFont.body.semibold, Color.White)
    }
}

/** Save to Photos: the picture goes into Pictures/Alma. Returns the error to show, or null. */
private fun saveToGallery(context: Context, image: Bitmap): String? {
    val values = ContentValues().apply {
        put(MediaStore.Images.Media.DISPLAY_NAME, "Alma-${System.currentTimeMillis()}.png")
        put(MediaStore.Images.Media.MIME_TYPE, "image/png")
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            put(MediaStore.Images.Media.RELATIVE_PATH, Environment.DIRECTORY_PICTURES + "/Alma")
            put(MediaStore.Images.Media.IS_PENDING, 1)
        }
    }
    val resolver = context.contentResolver
    val uri: Uri = try {
        resolver.insert(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, values)
    } catch (_: SecurityException) {
        null
    } ?: return "Allow Alma to add photos in Settings to save images."
    return try {
        val ok = resolver.openOutputStream(uri)?.use { image.compress(Bitmap.CompressFormat.PNG, 100, it) } ?: false
        if (!ok) {
            resolver.delete(uri, null, null)
            return "This image couldn't be encoded."
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            resolver.update(uri, ContentValues().apply { put(MediaStore.Images.Media.IS_PENDING, 0) }, null, null)
        }
        null
    } catch (e: Exception) {
        runCatching { resolver.delete(uri, null, null) }
        e.localizedMessage ?: "This image couldn't be saved."
    }
}

/** `ShareLink(item: Image)`: the picture goes to the share sheet through the app's FileProvider. */
private suspend fun shareImage(context: Context, image: Bitmap) {
    val uri: Uri? = withContext(Dispatchers.IO) {
        try {
            val dir = File(context.cacheDir, "share").apply { mkdirs() }
            val file = File(dir, "Image.png")
            file.outputStream().use { image.compress(Bitmap.CompressFormat.PNG, 100, it) }
            androidx.core.content.FileProvider.getUriForFile(context, context.packageName + ".files", file)
        } catch (_: Exception) {
            null
        }
    }
    if (uri == null) return
    val send = Intent(Intent.ACTION_SEND).setType("image/png")
        .putExtra(Intent.EXTRA_STREAM, uri)
        .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
    runCatching { context.startActivity(Intent.createChooser(send, "Image").addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
}

// MARK: - Zoom + pan + pull-to-dismiss

private const val ZOOM_MAX = 4f

/** How far the open picture is zoomed in, where, and what it was when the last gesture ended. */
@Stable
private class Zoom {
    val scale = Animatable(1f)
    val panX = Animatable(0f)
    val panY = Animatable(0f)
    /** The point of the picture it grows about, [0, 1] of its sides. */
    val anchorX = Animatable(0.5f)
    val anchorY = Animatable(0.5f)
    var lastScale = 1f
    var lastPan = Offset.Zero
    /** From the second finger's touch until the picture is back at its fitted size. */
    var wanted by mutableStateOf(false)
}

/** A page's picture at its fitted size, the open page's with its [zoom] and playing when it is one that moves. */
@Composable
private fun Picture(image: Bitmap, room: IntSize, zoom: Zoom?, moving: AnimatedImageDrawable?) {
    val density = LocalDensity.current
    val fitted = fitted(image, room.width.toFloat(), room.height.toFloat())
    PlayingImage(
        image, moving,
        name = if (zoom != null) "Image" else null,
        modifier = Modifier
            .size(with(density) { fitted.width.toDp() }, with(density) { fitted.height.toDp() })
            .graphicsLayer {
                zoom ?: return@graphicsLayer
                scaleX = zoom.scale.value
                scaleY = zoom.scale.value
                transformOrigin = TransformOrigin(zoom.anchorX.value, zoom.anchorY.value)
                translationX = zoom.panX.value
                translationY = zoom.panY.value
            },
    )
}

private fun fitted(image: Bitmap?, w: Float, h: Float): Size {
    if (image == null || image.width <= 0 || image.height <= 0) return Size(w, h)
    val ratio = min(w / image.width, h / image.height)
    return Size(image.width * ratio, image.height * ratio)
}

/** Every gesture of the viewer, on the room the pages move in rather than on
 *  a page: it stays put under the finger, and a picture that comes in sharper
 *  halfway through a pinch doesn't end it. */
@Composable
private fun Modifier.pagesAndZoom(
    zoom: Zoom,
    settle: AnimationSpec<Float>,
    /** The open picture, once it is there. */
    picture: () -> Bitmap?,
    onZoomed: (Boolean) -> Unit,
    /** The pull-down offset, (dx × 0.4, dy) in pixels. */
    onDrag: (Float, Float) -> Unit,
    onDragReset: (Float, Float) -> Unit,
    /** A sideways swipe at rest turns [pages] instead of pulling: where they
     *  are as it starts, where it takes them, then where it leaves them, the
     *  projected end, and x velocity. */
    pages: Boolean,
    onPageHold: () -> Float,
    onPageDrag: (Float) -> Unit,
    onPageEnd: (Float, Float, Float) -> Unit,
    dismiss: () -> Unit,
): Modifier {
    val scope = rememberCoroutineScope()
    val picture by rememberUpdatedState(picture)
    val onZoomed by rememberUpdatedState(onZoomed)
    val onDrag by rememberUpdatedState(onDrag)
    val onDragReset by rememberUpdatedState(onDragReset)
    val onPageHold by rememberUpdatedState(onPageHold)
    val onPageDrag by rememberUpdatedState(onPageDrag)
    val onPageEnd by rememberUpdatedState(onPageEnd)
    val dismiss by rememberUpdatedState(dismiss)

    fun PointerInputScope.anchorAt(location: Offset): Pair<Float, Float> {
        val f = fitted(picture(), size.width.toFloat(), size.height.toFloat())
        return ((location.x - (size.width - f.width) / 2) / f.width).coerceIn(0f, 1f) to
            ((location.y - (size.height - f.height) / 2) / f.height).coerceIn(0f, 1f)
    }

    /** Keep the scaled image covering the viewport; never let it drift off into empty space. */
    fun PointerInputScope.clampedPan(p: Offset, s: Float): Offset {
        val bw = size.width.toFloat()
        val bh = size.height.toFloat()
        val f = fitted(picture(), bw, bh)
        val scaledW = f.width * s
        val scaledH = f.height * s
        // The anchor shifts where the scaled image sits; account for it.
        val left = (bw - f.width) / 2 - (zoom.anchorX.value * f.width) * (s - 1)
        val top = (bh - f.height) / 2 - (zoom.anchorY.value * f.height) * (s - 1)
        val x = if (scaledW <= bw) (bw - scaledW) / 2 - left else p.x.coerceIn(bw - scaledW - left, -left)
        val y = if (scaledH <= bh) (bh - scaledH) / 2 - top else p.y.coerceIn(bh - scaledH - top, -top)
        return Offset(x, y)
    }

    fun animateAll(s: Float, pan: Offset, anchor: Pair<Float, Float>? = null) {
        scope.launch { zoom.scale.animateTo(s, settle) }
        scope.launch { zoom.panX.animateTo(pan.x, settle) }
        scope.launch { zoom.panY.animateTo(pan.y, settle) }
        if (anchor != null) {
            scope.launch { zoom.anchorX.animateTo(anchor.first, settle) }
            scope.launch { zoom.anchorY.animateTo(anchor.second, settle) }
        }
        zoom.lastScale = s
        zoom.lastPan = pan
        zoom.wanted = s > 1
        onZoomed(s > 1)
    }

    return pointerInput(zoom) {
        detectTapGestures(onDoubleTap = { location ->
            if (picture() == null) return@detectTapGestures
            Haptics.selection()
            if (zoom.scale.value > 1) {
                animateAll(1f, Offset.Zero, 0.5f to 0.5f)
            } else {
                val a = anchorAt(location)
                scope.launch(start = CoroutineStart.UNDISPATCHED) { zoom.anchorX.snapTo(a.first); zoom.anchorY.snapTo(a.second) }
                animateAll(2.5f, Offset.Zero)
            }
        })
    }.pointerInput(zoom, pages) {
        val minDrag = 6.dp.toPx()
        awaitEachGesture {
            val down = awaitFirstDown(requireUnconsumed = false)
            val start = down.position
            val tracker = VelocityTracker()
            tracker.addPosition(down.uptimeMillis, start)
            var dragging = false
            /** Whether the drag under way pages sideways, decided by its first move. */
            var paging: Boolean? = null
            var pageFrom = 0f
            var translation = Offset.Zero
            var pinching = false
            var pinchStartDistance = 0f
            while (true) {
                val event = awaitPointerEvent()
                val pressed = event.changes.filter { it.pressed }
                if (pressed.isEmpty()) break
                if (pressed.size >= 2 && picture() != null) {
                    // MagnifyGesture: two fingers zoom about where they first met.
                    val a = pressed[0].position
                    val b = pressed[1].position
                    val dist = (a - b).getDistance()
                    if (!pinching) {
                        pinching = true
                        zoom.wanted = true
                        pinchStartDistance = max(dist, 1f)
                        if (zoom.lastScale == 1f && zoom.scale.value == 1f) {
                            val an = anchorAt((a + b) / 2f)
                            scope.launch(start = CoroutineStart.UNDISPATCHED) { zoom.anchorX.snapTo(an.first); zoom.anchorY.snapTo(an.second) }
                        }
                    }
                    val magnification = dist / pinchStartDistance
                    val s = (zoom.lastScale * magnification).coerceIn(0.7f, ZOOM_MAX * 1.3f)
                    scope.launch(start = CoroutineStart.UNDISPATCHED) { zoom.scale.snapTo(s) }
                    onZoomed(s > 1.02f)
                    event.changes.forEach { if (it.positionChanged()) it.consume() }
                    continue
                }
                if (pinching) continue
                val c = pressed.firstOrNull { it.id == down.id } ?: pressed[0]
                tracker.addPosition(c.uptimeMillis, c.position)
                translation = c.position - start
                if (!dragging) {
                    if (translation.getDistance() < minDrag) continue
                    dragging = true
                }
                c.consume()
                if (zoom.scale.value > 1) {
                    scope.launch(start = CoroutineStart.UNDISPATCHED) { zoom.panX.snapTo(zoom.lastPan.x + translation.x); zoom.panY.snapTo(zoom.lastPan.y + translation.y) }
                } else {
                    val sideways = paging ?: (pages && abs(translation.x) > abs(translation.y)).also {
                        paging = it
                        if (it) pageFrom = onPageHold()
                    }
                    if (sideways) onPageDrag(pageFrom + translation.x)
                    // Pull-down: the image follows the finger, the backdrop thins.
                    else onDrag(translation.x * 0.4f, translation.y)
                }
            }

            if (pinching) {
                // Magnify ended.
                val s = zoom.scale.value.coerceIn(1f, ZOOM_MAX)
                // A swipe the second finger cut short leaves the pages between two.
                if (paging == true) onPageEnd(0f, 0f, 0f)
                if (s <= 1.02f) animateAll(1f, Offset.Zero, 0.5f to 0.5f)
                else animateAll(s, clampedPan(Offset(zoom.panX.value, zoom.panY.value), s))
                return@awaitEachGesture
            }
            if (!dragging) return@awaitEachGesture
            val v = tracker.calculateVelocity()
            val predicted = translation + Offset(v.x * projection, v.y * projection)
            if (zoom.scale.value > 1) {
                animateAll(zoom.scale.value, clampedPan(Offset(zoom.panX.value, zoom.panY.value), zoom.scale.value))
            } else if (paging == true) {
                onPageEnd(pageFrom + translation.x, pageFrom + predicted.x, v.x)
            } else {
                // Where the finger is heading matters more than where it is.
                if (abs(translation.y).toDp() > 120.dp || abs(predicted.y).toDp() > 260.dp) {
                    Haptics.impact(Haptics.Impact.Light)
                    dismiss()
                } else {
                    onDragReset(v.x, v.y)
                }
            }
        }
    }
}
