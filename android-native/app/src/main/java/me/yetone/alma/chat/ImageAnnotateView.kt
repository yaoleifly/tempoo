// Mark up an image and hand it to the AI to edit: the phone's take on the
// desktop's Annotate & Edit. Draw on the spots to change (a box, a circle,
// an arrow or a free stroke); each mark gets a number and a note saying
// what to do there; an optional overall note covers the rest. Apply
// flattens the marks and numbers onto the image at full resolution and
// sends it with the notes, so the model can match "②" to the spot.
//
// Coordinates are normalized to [0, 1] of the image, the way the desktop
// annotator keeps them, so the same marks draw crisply at the fitted size
// on screen and at the image's own size on export.
// Port of Chat/ImageAnnotateView.swift.

package me.yetone.alma.chat

import android.graphics.Bitmap
import android.graphics.Paint
import android.graphics.Typeface
import android.os.LocaleList
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animate
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.draw.scale
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.asAndroidPath
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.drawIntoCanvas
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.nativeCanvas
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.zIndex
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import me.yetone.alma.design.AlertButton
import me.yetone.alma.design.IosAlert
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.Motion
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.SpinnerSize
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.bold
import me.yetone.alma.design.floatingChrome
import me.yetone.alma.design.medium
import me.yetone.alma.design.pressable
import me.yetone.alma.design.semibold
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue
import java.io.ByteArrayOutputStream
import java.util.UUID
import kotlin.math.PI
import kotlin.math.abs
import kotlin.math.atan2
import kotlin.math.cos
import kotlin.math.floor
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt
import kotlin.math.sin

object ImageAnnotation {
    enum class Tool(val symbol: String, val label: String) {
        rect("rectangle", "Box"),
        ellipse("circle", "Circle"),
        arrow("arrow.up.right", "Arrow"),
        brush("scribble", "Draw"),
    }

    sealed class Geometry {
        data class Brush(val points: List<Offset>) : Geometry()
        data class Shape(val tool: Tool, val a: Offset, val b: Offset) : Geometry()

        val bounds: Rect
            get() = when (this) {
                is Brush -> {
                    val f = points.firstOrNull() ?: return Rect.Zero
                    var l = f.x; var t = f.y; var r = f.x; var b = f.y
                    for (p in points.drop(1)) { l = min(l, p.x); t = min(t, p.y); r = max(r, p.x); b = max(b, p.y) }
                    Rect(l, t, r, b)
                }
                is Shape -> Rect(min(a.x, b.x), min(a.y, b.y), max(a.x, b.x), max(a.y, b.y))
            }

        /**
         * Where the number sits: the first point of a stroke, the tail of
         * an arrow, the top-left corner of a box or circle.
         */
        val badgeAnchor: Offset
            get() = when (this) {
                is Brush -> points.firstOrNull() ?: Offset.Zero
                is Shape -> if (tool == Tool.arrow) a else bounds.topLeft
            }
    }

    data class Region(
        val id: String = UUID.randomUUID().toString(),
        val index: Int,
        val geometry: Geometry,
        val colorHex: String,
        val label: String = "",
    )

    /** What Apply hands back: the flattened image plus the notes. */
    class Result(
        /**
         * The flattened image: JPEG for opaque pictures, PNG only when the
         * source really has see-through pixels.
         */
        val data: ByteArray,
        val mediaType: String,
        val marks: List<Mark>,
        val note: String,
    ) {
        data class Mark(val index: Int, val colorHex: String, val label: String)

        val filename: String get() = if (mediaType == "image/png") "annotated-edit.png" else "annotated-edit.jpg"
    }

    /** The desktop's palette, in the same order. */
    val colors = listOf("#ef4444", "#f59e0b", "#84cc16", "#06b6d4", "#d946ef", "#ffffff")

    /** Longest side of the exported image, like the desktop's canvas cap. */
    const val maxExportSide: Float = 2200f

    // MARK: Geometry → paths

    fun path(geometry: Geometry, size: Size): Path {
        val path = Path()
        when (geometry) {
            is Geometry.Brush -> {
                val f = geometry.points.firstOrNull() ?: return path
                scaled(f, size).let { path.moveTo(it.x, it.y) }
                for (p in geometry.points.drop(1)) scaled(p, size).let { path.lineTo(it.x, it.y) }
            }
            is Geometry.Shape -> when (geometry.tool) {
                Tool.rect -> path.addRect(rect(geometry.a, geometry.b, size))
                Tool.ellipse -> path.addOval(rect(geometry.a, geometry.b, size))
                Tool.arrow, Tool.brush -> {
                    scaled(geometry.a, size).let { path.moveTo(it.x, it.y) }
                    scaled(geometry.b, size).let { path.lineTo(it.x, it.y) }
                }
            }
        }
        return path
    }

    /** The filled head of an arrow, sized to its stroke. */
    fun arrowHead(geometry: Geometry, size: Size, lineWidth: Float): Path? {
        if (geometry !is Geometry.Shape || geometry.tool != Tool.arrow) return null
        val a = scaled(geometry.a, size)
        val b = scaled(geometry.b, size)
        val angle = atan2(b.y - a.y, b.x - a.x)
        val head = max(lineWidth * 3.5f, 10f)
        val p = Path()
        p.moveTo(b.x, b.y)
        p.lineTo(b.x - head * cos(angle - PI.toFloat() / 6), b.y - head * sin(angle - PI.toFloat() / 6))
        p.lineTo(b.x - head * cos(angle + PI.toFloat() / 6), b.y - head * sin(angle + PI.toFloat() / 6))
        p.close()
        return p
    }

    fun lineWidth(size: Size): Float = max(2f, (min(size.width, size.height) * 0.006f).roundToInt().toFloat())
    fun badgeRadius(size: Size): Float = max(10f, (min(size.width, size.height) * 0.022f).roundToInt().toFloat())

    fun badgeCenter(geometry: Geometry, size: Size, r: Float = badgeRadius(size)): Offset {
        val p = scaled(geometry.badgeAnchor, size)
        return Offset(min(max(p.x, r), size.width - r), min(max(p.y, r), size.height - r))
    }

    private fun scaled(p: Offset, size: Size) = Offset(p.x * size.width, p.y * size.height)
    private fun rect(a: Offset, b: Offset, size: Size) =
        Rect(min(a.x, b.x) * size.width, min(a.y, b.y) * size.height, max(a.x, b.x) * size.width, max(a.y, b.y) * size.height)

    // MARK: Export

    /**
     * JPEG quality for the flattened export. 0.88 keeps marks and text crisp
     * while a 2200 px picture lands around 300–600 KB instead of the 4–10 MB
     * a PNG of the same frame costs; that PNG is what made Apply crawl over
     * a phone uplink (the relay ships the whole body as one base64 frame).
     */
    const val jpegQuality: Float = 0.88f

    private fun software(image: Bitmap): Bitmap =
        if (image.config == Bitmap.Config.HARDWARE) image.copy(Bitmap.Config.ARGB_8888, false) else image

    /**
     * Whether any pixel is actually see-through. Images that merely carry an
     * alpha channel (every Mac screenshot does) count as opaque, so they can
     * go out as JPEG. Samples a 64 px render: a hole big enough to matter
     * in the edit survives the downscale as a non-opaque sample.
     */
    fun hasTransparency(image: Bitmap): Boolean {
        if (!image.hasAlpha()) return false
        val side = 64
        val small = Bitmap.createScaledBitmap(software(image), side, side, false)
        val pixels = IntArray(side * side)
        small.getPixels(pixels, 0, side, 0, 0, side, side)
        if (small !== image) small.recycle()
        return pixels.any { (it ushr 24) < 250 }
    }

    /**
     * The image with every mark and number painted on, at its own size
     * (capped). Runs off the main thread: a 2200 px render is work.
     */
    fun flatten(image: Bitmap, regions: List<Region>): Pair<ByteArray, String>? {
        val pxW = image.width.toFloat()
        val pxH = image.height.toFloat()
        if (pxW <= 0 || pxH <= 0) return null
        val k = min(1f, maxExportSide / max(pxW, pxH))
        val w = (pxW * k).roundToInt()
        val h = (pxH * k).roundToInt()
        val size = Size(w.toFloat(), h.toFloat())
        val transparent = hasTransparency(image)
        val out = Bitmap.createBitmap(w, h, Bitmap.Config.ARGB_8888)
        val cg = android.graphics.Canvas(out)
        if (!transparent) cg.drawColor(android.graphics.Color.WHITE)
        cg.drawBitmap(software(image), null, android.graphics.RectF(0f, 0f, size.width, size.height), Paint(Paint.FILTER_BITMAP_FLAG))
        val width = lineWidth(size)
        val radius = badgeRadius(size)
        val stroke = Paint(Paint.ANTI_ALIAS_FLAG).apply {
            style = Paint.Style.STROKE
            strokeCap = Paint.Cap.ROUND
            strokeJoin = Paint.Join.ROUND
            strokeWidth = width
        }
        val fill = Paint(Paint.ANTI_ALIAS_FLAG).apply { style = Paint.Style.FILL }
        val text = Paint(Paint.ANTI_ALIAS_FLAG).apply {
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            textSize = radius * 1.25f
            textAlign = Paint.Align.CENTER
        }
        for (r in regions) {
            val color = hexColor(r.colorHex) ?: Color(0xFFFF3B30)
            stroke.color = color.toArgb()
            stroke.strokeWidth = width
            fill.color = color.toArgb()
            cg.drawPath(path(r.geometry, size).asAndroidPath(), stroke)
            arrowHead(r.geometry, size, width)?.let { cg.drawPath(it.asAndroidPath(), fill) }
            val c = badgeCenter(r.geometry, size, radius)
            cg.drawCircle(c.x, c.y, radius, fill)
            stroke.color = android.graphics.Color.argb((0.35f * 255).roundToInt(), 0, 0, 0)
            stroke.strokeWidth = max(2f, radius * 0.12f)
            cg.drawCircle(c.x, c.y, radius, stroke)
            text.color = if (color.isLight) Color(0.07f, 0.07f, 0.07f).toArgb() else android.graphics.Color.WHITE
            val fm = text.fontMetrics
            cg.drawText("${r.index}", c.x, c.y - (fm.ascent + fm.descent) / 2 + radius * 0.05f, text)
        }
        val bytes = ByteArrayOutputStream()
        val result = if (transparent) {
            out.compress(Bitmap.CompressFormat.PNG, 100, bytes)
            bytes.toByteArray() to "image/png"
        } else {
            out.compress(Bitmap.CompressFormat.JPEG, (jpegQuality * 100).roundToInt(), bytes)
            bytes.toByteArray() to "image/jpeg"
        }
        out.recycle()
        return result
    }
}

// MARK: - The page

private sealed class Editing {
    data class Region(val id: String) : Editing()
    data object Note : Editing()
}

private const val chipHeight = 26f

/** `.allowsHitTesting(false)` for a layer that stays laid out but must not take touches. */
private fun Modifier.hitTesting(enabled: Boolean): Modifier =
    if (enabled) this else pointerInput(Unit) {
        awaitPointerEventScope {
            while (true) awaitPointerEvent(PointerEventPass.Initial).changes.forEach { it.consume() }
        }
    }

@Composable
fun ImageAnnotateView(
    image: Bitmap,
    onCancel: () -> Unit,
    /** Upload + send; throws to keep the page up with the error shown. */
    onApply: suspend (ImageAnnotation.Result) -> Unit,
    /** Hands the marked-up image to a message being written instead of
     *  sending it: a mark alone is enough, the words can follow there. */
    drafting: Boolean = false,
    /** The picture with every pixel the export takes, where [image] may still
     *  be the smaller one it was opened with. */
    exact: suspend () -> Bitmap? = { null },
) {
    val regions = remember { mutableStateListOf<ImageAnnotation.Region>() }
    val undone = remember { mutableStateListOf<ImageAnnotation.Region>() }
    var draft by remember { mutableStateOf<ImageAnnotation.Geometry?>(null) }
    var tool by remember { mutableStateOf(ImageAnnotation.Tool.brush) }
    var colorHex by remember { mutableStateOf(ImageAnnotation.colors[0]) }
    var note by remember { mutableStateOf("") }
    var editing by remember { mutableStateOf<Editing?>(null) }
    var fieldText by remember { mutableStateOf("") }
    var applying by remember { mutableStateOf(false) }
    var failure by remember { mutableStateOf<String?>(null) }
    var fieldFocused by remember { mutableStateOf(false) }
    // How far the picture is zoomed in, and how far it is moved from the
    // middle, in px. Marks stay in image coordinates, so neither touches them.
    var zoom by remember { mutableStateOf(1f) }
    var pan by remember { mutableStateOf(Offset.Zero) }
    val reduceMotion = LocalReduceMotion.current
    val scope = rememberCoroutineScope()
    val focus = remember { FocusRequester() }
    val focusManager = LocalFocusManager.current
    val keyboard = LocalSoftwareKeyboardController.current
    val density = LocalDensity.current

    val labeledCount = regions.count { it.label.trim().isNotEmpty() }
    val canApply = !applying && (labeledCount > 0 || (drafting && regions.isNotEmpty()) || note.trim().isNotEmpty())
    val color = hexColor(colorHex) ?: Color.Red

    // MARK: Actions

    fun commitField() {
        val target = editing ?: return
        val text = fieldText.trim()
        when (target) {
            is Editing.Region -> {
                val i = regions.indexOfFirst { it.id == target.id }
                if (i >= 0) regions[i] = regions[i].copy(label = text)
            }
            Editing.Note -> note = text
        }
        fieldFocused = false
        editing = null
    }

    fun beginEditing(target: Editing) {
        if (editing != null) commitField()
        fieldText = when (target) {
            is Editing.Region -> regions.firstOrNull { it.id == target.id }?.label ?: ""
            Editing.Note -> note
        }
        editing = target
        fieldFocused = true
    }

    fun renumber() {
        for (i in regions.indices) regions[i] = regions[i].copy(index = i + 1)
    }

    fun removeEditingRegion() {
        val target = editing as? Editing.Region ?: return
        Haptics.impact(Haptics.Impact.Light)
        fieldFocused = false
        editing = null
        regions.removeAll { it.id == target.id }
        renumber()
    }

    fun undo() {
        val last = regions.lastOrNull() ?: return
        Haptics.selection()
        if (editing == Editing.Region(last.id)) { fieldFocused = false; editing = null }
        regions.removeAt(regions.size - 1)
        undone.add(last)
    }

    fun redo() {
        val next = undone.removeLastOrNull() ?: return
        Haptics.selection()
        regions.add(next.copy(index = regions.size + 1))
    }

    fun cancel() {
        Haptics.selection()
        fieldFocused = false
        onCancel()
    }

    fun apply() {
        if (!canApply) return
        if (editing != null) commitField()
        Haptics.impact(Haptics.Impact.Medium)
        applying = true
        val snapshot = regions.toList()
        val marks = snapshot
            // A draft keeps unlabelled marks as numbered lines to fill in.
            .filter { drafting || it.label.trim(' ', '\t').isNotEmpty() }
            .map { ImageAnnotation.Result.Mark(it.index, it.colorHex, it.label.trim(' ', '\t')) }
        val trimmedNote = note.trim()
        scope.launch {
            val whole = exact() ?: image
            val flat = withContext(Dispatchers.Default) { runCatching { ImageAnnotation.flatten(whole, snapshot) }.getOrNull() }
            if (flat == null) {
                applying = false
                failure = "The image couldn't be rendered."
                return@launch
            }
            try {
                onApply(ImageAnnotation.Result(flat.first, flat.second, marks, trimmedNote))
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                Haptics.notify(Haptics.Notify.Error)
                applying = false
                failure = e.localizedMessage ?: e.toString()
            }
        }
    }

    LaunchedEffect(fieldFocused) {
        if (fieldFocused) {
            runCatching { focus.requestFocus() }
            keyboard?.show()
        } else {
            focusManager.clearFocus()
        }
    }
    LaunchedEffect(Unit) {
        // Two labelled marks and a note, for screenshot runs.
        if (DevFlags.env("ALMA_DEV_ANNOTATE_SAMPLE") == "1") {
            regions.clear()
            regions.addAll(
                listOf(
                    ImageAnnotation.Region(index = 1, geometry = ImageAnnotation.Geometry.Shape(ImageAnnotation.Tool.rect, Offset(0.12f, 0.18f), Offset(0.46f, 0.42f)), colorHex = ImageAnnotation.colors[0], label = "Make this sign bigger"),
                    ImageAnnotation.Region(index = 2, geometry = ImageAnnotation.Geometry.Shape(ImageAnnotation.Tool.arrow, Offset(0.82f, 0.78f), Offset(0.62f, 0.6f)), colorHex = ImageAnnotation.colors[3], label = "Remove the car"),
                    ImageAnnotation.Region(index = 3, geometry = ImageAnnotation.Geometry.Brush(listOf(Offset(0.2f, 0.7f), Offset(0.26f, 0.66f), Offset(0.33f, 0.72f), Offset(0.4f, 0.67f), Offset(0.46f, 0.73f))), colorHex = ImageAnnotation.colors[1]),
                ),
            )
            note = "Keep the lighting as it is"
        }
    }

    // The keyboard rides under the bottom bar only; the picture stays put.
    val imeLift = with(density) {
        max(0, WindowInsets.ime.getBottom(this) - WindowInsets.navigationBars.getBottom(this)).toDp()
    }

    CompositionLocalProvider(LocalDark provides true) {
        Column(Modifier.fillMaxSize().background(Color.Black)) {
            // MARK: Top bar
            Row(
                Modifier.fillMaxWidth().statusBarsPadding()
                    .padding(horizontal = Theme.Spacing.gutter).padding(top = 4.dp, bottom = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                TopGlyph("xmark", "Cancel", enabled = true) { cancel() }
                Spacer(Modifier.weight(1f))
                TopGlyph("arrow.uturn.backward", "Undo", enabled = regions.isNotEmpty()) { undo() }
                TopGlyph("arrow.uturn.forward", "Redo", enabled = undone.isNotEmpty()) { redo() }
                val tintAlpha by animateFloatAsState(if (canApply) 0.95f else 0.35f, Motion.snappy(), label = "apply-tint")
                Row(
                    Modifier.height(40.dp)
                        .floatingChrome(CircleShape, tint = Theme.accent.copy(alpha = tintAlpha))
                        .pressable(enabled = canApply) { apply() }
                        .padding(horizontal = 14.dp)
                        .semantics { contentDescription = if (drafting) "Add to message" else "Apply edit" },
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    if (applying) {
                        Spinner(SpinnerSize.small, Color.White)
                    } else {
                        Sym(if (drafting) "text.badge.plus" else "paperplane.fill", IosFont.footnote.semibold, Color.White)
                    }
                    T(if (drafting) "Add" else if (applying) "Sending" else "Apply", IosFont.subheadline.semibold, Color.White)
                }
            }

            // MARK: Stage
            // A zoomed picture stops at the bars instead of running under them.
            BoxWithConstraints(Modifier.weight(1f).fillMaxWidth().then(if (zoom > 1f) Modifier.clipToBounds() else Modifier).padding(horizontal = 12.dp, vertical = 8.dp)) {
                val bw = constraints.maxWidth.toFloat()
                val bh = constraints.maxHeight.toFloat()
                val fitted = run {
                    if (image.width <= 0 || image.height <= 0 || bw <= 0 || bh <= 0) return@run Size(bw, bh)
                    val ratio = min(bw / image.width, bh / image.height)
                    Size(floor(image.width * ratio), floor(image.height * ratio))
                }
                val shown = Size(fitted.width * zoom, fitted.height * zoom)
                val origin = Offset((bw - shown.width) / 2 + pan.x, (bh - shown.height) / 2 + pan.y)
                val maxZoom = 8f

                /** Topmost mark under the point, with some give for thin lines. */
                fun hitRegion(p: Offset): ImageAnnotation.Region? {
                    val pad = 0.02f
                    return regions.lastOrNull { it.geometry.bounds.inflate(pad).contains(p) }
                }

                // Laid out at the fitted size and zoomed by its layer: a
                // size past the stage's would be clamped to it. The layer
                // redraws the marks at the zoomed scale, so they stay sharp.
                Box(
                    Modifier
                        .offset { IntOffset(((bw - fitted.width) / 2).roundToInt(), ((bh - fitted.height) / 2).roundToInt()) }
                        .size(with(density) { fitted.width.toDp() }, with(density) { fitted.height.toDp() })
                        .graphicsLayer {
                            scaleX = zoom
                            scaleY = zoom
                            translationX = pan.x
                            translationY = pan.y
                        },
                ) {
                    Image(
                        image.asImageBitmap(), null,
                        Modifier.fillMaxSize().clip(RoundedCornerShape(10.dp)),
                        contentScale = ContentScale.FillBounds,
                    )
                    // The marks and their numbers. They grow with the picture,
                    // so what is on screen is what the export paints.
                    Canvas(Modifier.fillMaxSize()) {
                        val w = max(1.5f * density.density, min(size.width, size.height) * 0.006f)
                        val r = max(9f * density.density, min(size.width, size.height) * 0.022f)
                        for (region in regions) {
                            drawMark(region.geometry, region.index, hexColor(region.colorHex) ?: Color.Red, w, r)
                        }
                        draft?.let { drawMark(it, regions.size + 1, color, w, r) }
                    }
                }

                // One finger draws (a tap on an existing mark opens its note);
                // two zoom and move the picture, keeping the spot under them
                // under them. A second finger landing mid-stroke drops the
                // stroke, and the finger left after a pinch draws nothing.
                Box(
                    Modifier.fillMaxSize().pointerInput(fitted, bw, bh) {
                        // Read at event time: zoom and pan change mid-gesture.
                        fun shownNow() = Size(fitted.width * zoom, fitted.height * zoom)
                        fun originNow(): Offset {
                            val s = shownNow()
                            return Offset((bw - s.width) / 2 + pan.x, (bh - s.height) / 2 + pan.y)
                        }
                        fun normalized(p: Offset): Offset {
                            val s = shownNow()
                            val o = originNow()
                            return Offset(((p.x - o.x) / s.width).coerceIn(0f, 1f), ((p.y - o.y) / s.height).coerceIn(0f, 1f))
                        }
                        awaitEachGesture {
                            val down = awaitFirstDown(requireUnconsumed = false)
                            down.consume()
                            val writing = editing != null
                            // A stroke starts on the picture (or just off its edge).
                            val slop = 16.dp.toPx()
                            val o0 = originNow()
                            val s0 = shownNow()
                            val onPicture = down.position.x >= o0.x - slop && down.position.y >= o0.y - slop &&
                                down.position.x <= o0.x + s0.width + slop && down.position.y <= o0.y + s0.height + slop
                            var drawing = !writing && onPicture
                            if (drawing) {
                                val start = normalized(down.position)
                                draft = if (tool == ImageAnnotation.Tool.brush) ImageAnnotation.Geometry.Brush(listOf(start)) else ImageAnnotation.Geometry.Shape(tool, start, start)
                            }
                            var pinched = false
                            var pinchIds: Pair<Any, Any>? = null
                            var startZoom = zoom
                            var startPan = pan
                            var startCentroid = Offset.Zero
                            var startDistance = 1f
                            var last = down.position
                            while (true) {
                                val ev = awaitPointerEvent()
                                val pressed = ev.changes.filter { it.pressed }
                                if (pressed.isEmpty()) {
                                    ev.changes.firstOrNull { it.id == down.id }?.let { last = it.position }
                                    ev.changes.forEach { it.consume() }
                                    break
                                }
                                if (pressed.size >= 2) {
                                    if (drawing) { drawing = false; draft = null }
                                    pinched = true
                                    val a = pressed[0].position
                                    val b = pressed[1].position
                                    val c = (a + b) / 2f
                                    val d = (a - b).getDistance()
                                    val ids = pressed[0].id to pressed[1].id
                                    if (ids != pinchIds) {
                                        // A new pair (or a finger swapped in): carry on from here.
                                        pinchIds = ids
                                        startZoom = zoom
                                        startPan = pan
                                        startCentroid = c
                                        startDistance = max(d, 1f)
                                    } else {
                                        val z = (startZoom * d / startDistance).coerceIn(0.8f, maxZoom * 1.2f)
                                        val center = Offset(bw / 2, bh / 2)
                                        val from = Size(fitted.width * startZoom, fitted.height * startZoom)
                                        val fromOrigin = Offset(center.x - from.width / 2 + startPan.x, center.y - from.height / 2 + startPan.y)
                                        val ux = (startCentroid.x - fromOrigin.x) / max(from.width, 1f)
                                        val uy = (startCentroid.y - fromOrigin.y) / max(from.height, 1f)
                                        val to = Size(fitted.width * z, fitted.height * z)
                                        zoom = z
                                        pan = Offset(c.x - ux * to.width + to.width / 2 - center.x, c.y - uy * to.height + to.height / 2 - center.y)
                                    }
                                } else if (drawing) {
                                    val ch = ev.changes.firstOrNull { it.id == down.id }
                                    if (ch == null || !ch.pressed) {
                                        // The drawing finger lifted while another stays down.
                                        ch?.let { last = it.position }
                                        drawing = false
                                        draft = null
                                    } else if (ch.position != ch.previousPosition) {
                                        last = ch.position
                                        val n = normalized(ch.position)
                                        draft = when (val d = draft) {
                                            is ImageAnnotation.Geometry.Brush -> ImageAnnotation.Geometry.Brush(d.points + n)
                                            is ImageAnnotation.Geometry.Shape -> ImageAnnotation.Geometry.Shape(d.tool, d.a, n)
                                            null -> null
                                        }
                                    }
                                } else if (pinchIds != null) {
                                    // Down to one finger after a pinch: it settles now and draws nothing.
                                    pinchIds = null
                                }
                                ev.changes.forEach { it.consume() }
                            }
                            if (pinched) {
                                // Past the edges it gave a little; settle on release.
                                val z = zoom.coerceIn(1f, maxZoom)
                                val s = Size(fitted.width * z, fitted.height * z)
                                val slackX = max(0f, (s.width - bw) / 2)
                                val slackY = max(0f, (s.height - bh) / 2)
                                val settled = Offset(pan.x.coerceIn(-slackX, slackX), pan.y.coerceIn(-slackY, slackY))
                                if (z != zoom || settled != pan) {
                                    val z0 = zoom
                                    val p0 = pan
                                    scope.launch {
                                        animate(0f, 1f, animationSpec = if (reduceMotion) tween(0) else Motion.snappy()) { t, _ ->
                                            zoom = z0 + (z - z0) * t
                                            pan = p0 + (settled - p0) * t
                                        }
                                    }
                                }
                                return@awaitEachGesture
                            }
                            if (writing) {
                                // A tap while writing just closes the field.
                                commitField()
                                return@awaitEachGesture
                            }
                            if (!drawing) return@awaitEachGesture
                            val d = draft ?: return@awaitEachGesture
                            draft = null
                            val b = d.bounds
                            val tiny = if (d is ImageAnnotation.Geometry.Brush) d.points.size < 2 || (b.width < 0.01f && b.height < 0.01f) else b.width < 0.01f && b.height < 0.01f
                            if (tiny) {
                                hitRegion(normalized(last))?.let { beginEditing(Editing.Region(it.id)) }
                                return@awaitEachGesture
                            }
                            val region = ImageAnnotation.Region(index = regions.size + 1, geometry = d, colorHex = colorHex)
                            regions.add(region)
                            undone.clear()
                            Haptics.impact(Haptics.Impact.Light)
                            beginEditing(Editing.Region(region.id))
                        }
                    },
                )

                // MARK: Chips
                // A note chip beside each mark: the number and what to change there.
                // Tap to write or rewrite it. It hangs under the mark, or sits above
                // one near the bottom; it grows from the mark's left edge, or from its
                // right edge when the mark is on the right, so it stays on the picture.
                val chipH = with(density) { chipHeight.dp.toPx() }
                val gap = with(density) { 8.dp.toPx() }
                regions.forEach { r ->
                    androidx.compose.runtime.key(r.id) {
                        val b = r.geometry.bounds
                        val below = b.bottom < 0.84f
                        val fromLeft = b.left < 0.5f
                        val y = origin.y + (if (below) b.bottom * shown.height + gap else b.top * shown.height - chipH - gap)
                        val left = origin.x + b.left * shown.width
                        val right = origin.x + b.right * shown.width
                        val frameW = max(with(density) { 60.dp.toPx() }, if (fromLeft) bw - left else right)
                        var shown by remember { mutableStateOf(reduceMotion) }
                        LaunchedEffect(Unit) { shown = true }
                        Box(
                            Modifier
                                .offset { IntOffset(if (fromLeft) left.roundToInt() else 0, y.roundToInt()) }
                                .width(with(density) { frameW.toDp() }),
                            contentAlignment = if (fromLeft) Alignment.CenterStart else Alignment.CenterEnd,
                        ) {
                            Appear(shown, enter = scaleIn(Motion.snappy(), initialScale = 0.8f) + fadeIn(Motion.snappy()), exit = scaleOut(Motion.snappy(), targetScale = 0.8f) + fadeOut(Motion.snappy())) {
                                Chip(r, active = editing == Editing.Region(r.id)) { beginEditing(Editing.Region(r.id)) }
                            }
                        }
                    }
                }

                Appear(
                    regions.isEmpty() && draft == null && editing == null,
                    enter = fadeIn(Motion.snappy()),
                    exit = fadeOut(Motion.snappy()),
                    modifier = Modifier.offset { IntOffset(0, (min(origin.y + shown.height, bh) - with(density) { 44.dp.toPx() }).roundToInt()) }.fillMaxWidth(),
                ) {
                    Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.TopCenter) {
                        T(
                            "Draw on the spots to change", IosFont.footnote, Color.White.copy(alpha = 0.9f),
                            Modifier.clip(CircleShape).background(Color.Black.copy(alpha = 0.55f)).padding(horizontal = 12.dp, vertical = 7.dp),
                        )
                    }
                }
            }

            // MARK: Bottom bar
            // Both layers stay laid out so the bar keeps one height and the
            // picture above never jumps; the note field slides over the tools.
            val writing = editing != null
            val spec = if (reduceMotion) tween<Float>(0) else Motion.snappy()
            val toolsAlpha by animateFloatAsState(if (writing) 0f else 1f, spec, label = "tools-alpha")
            val fieldAlpha by animateFloatAsState(if (writing) 1f else 0f, spec, label = "field-alpha")
            val toolsShift by animateFloatAsState(if (writing) 12f else 0f, spec, label = "tools-shift")
            val fieldShift by animateFloatAsState(if (writing) 0f else 16f, spec, label = "field-shift")
            Box(
                Modifier.fillMaxWidth().navigationBarsPadding().offset(y = -imeLift),
                contentAlignment = Alignment.BottomCenter,
            ) {
                Column(
                    Modifier.fillMaxWidth()
                        .zIndex(if (writing) 0f else 1f)
                        .hitTesting(!writing)
                        .alpha(toolsAlpha)
                        .offset(y = toolsShift.dp)
                        .padding(horizontal = Theme.Spacing.gutter).padding(top = 8.dp, bottom = 10.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    // Palette
                    Row(horizontalArrangement = Arrangement.spacedBy(14.dp)) {
                        ImageAnnotation.colors.forEach { hex ->
                            val c = hexColor(hex) ?: Color.Red
                            val selected = hex == colorHex
                            val s by animateFloatAsState(if (selected) 1.1f else 1f, Motion.snappy(), label = "swatch")
                            Box(
                                Modifier.size(32.dp)
                                    .pressable {
                                        Haptics.selection()
                                        colorHex = hex
                                    }
                                    .semantics { contentDescription = "Color $hex" },
                                contentAlignment = Alignment.Center,
                            ) {
                                // The ring sits 3dp outside the swatch, so the box is 28dp:
                                // inside a 22dp one it was squeezed under the fill.
                                Box(
                                    Modifier.size(28.dp).scale(s),
                                    contentAlignment = Alignment.Center,
                                ) {
                                    if (selected) Box(Modifier.fillMaxSize().border(2.dp, Color.White, CircleShape))
                                    Box(Modifier.size(22.dp).clip(CircleShape).background(c).border(1.dp, Color.Black.copy(alpha = 0.25f), CircleShape))
                                }
                            }
                        }
                    }
                    // Tools
                    Row(
                        Modifier.fillMaxWidth().floatingChrome(RoundedCornerShape(18.dp)).padding(4.dp),
                        horizontalArrangement = Arrangement.spacedBy(2.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        ImageAnnotation.Tool.entries.forEach { t ->
                            val selected = t == tool
                            Column(
                                Modifier.weight(1f).height(50.dp)
                                    .clip(RoundedCornerShape(14.dp))
                                    .background(if (selected) Color.White.copy(alpha = 0.16f) else Color.Transparent)
                                    .pressable {
                                        Haptics.selection()
                                        tool = t
                                    }
                                    .semantics { contentDescription = t.label },
                                horizontalAlignment = Alignment.CenterHorizontally,
                                verticalArrangement = Arrangement.spacedBy(3.dp, Alignment.CenterVertically),
                            ) {
                                val fg = if (selected) Color.White else Color.White.copy(alpha = 0.6f)
                                Sym(t.symbol, IosFont.body.semibold, fg)
                                T(t.label, IosFont.caption2.medium, fg)
                            }
                        }
                        Box(Modifier.padding(horizontal = 4.dp).size(1.dp, 28.dp).background(Color.White.copy(alpha = 0.15f)))
                        Column(
                            Modifier.size(56.dp, 50.dp)
                                .pressable { beginEditing(Editing.Note) }
                                .semantics { contentDescription = if (note.isEmpty()) "Add an overall note" else "Edit the overall note" },
                            horizontalAlignment = Alignment.CenterHorizontally,
                            verticalArrangement = Arrangement.spacedBy(3.dp, Alignment.CenterVertically),
                        ) {
                            val fg = if (note.isEmpty()) Color.White.copy(alpha = 0.6f) else Theme.accent
                            Sym(if (note.isEmpty()) "text.bubble" else "text.bubble.fill", IosFont.body.semibold, fg)
                            T("Note", IosFont.caption2.medium, fg)
                        }
                    }
                }

                // The field for one mark's note or the overall note, over the keyboard.
                val target = editing ?: Editing.Note
                val region = (target as? Editing.Region)?.let { e -> regions.firstOrNull { it.id == e.id } }
                val c = region?.let { hexColor(it.colorHex) } ?: Theme.accent
                Row(
                    Modifier.fillMaxWidth()
                        .zIndex(if (writing) 1f else 0f)
                        .hitTesting(writing)
                        .alpha(fieldAlpha)
                        .offset(y = fieldShift.dp)
                        .padding(horizontal = Theme.Spacing.gutter).padding(top = 8.dp, bottom = 10.dp)
                        .floatingChrome(RoundedCornerShape(22.dp))
                        .padding(start = 8.dp, end = 6.dp, top = 6.dp, bottom = 6.dp),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    if (region != null) {
                        Box(Modifier.size(26.dp).clip(CircleShape).background(c), contentAlignment = Alignment.Center) {
                            T("${region.index}", IosFont.caption.bold, if (c.isLight) Color(0.07f, 0.07f, 0.07f) else Color.White)
                        }
                    } else {
                        Box(Modifier.size(26.dp), contentAlignment = Alignment.Center) {
                            Sym("text.bubble", IosFont.footnote.semibold, Color.White)
                        }
                    }
                    Box(Modifier.weight(1f)) {
                        if (fieldText.isEmpty()) {
                            T(
                                if (region == null) "Overall note: style, lighting, keep unchanged…" else "What to change here?",
                                IosFont.body, Color.White.copy(alpha = 0.45f), maxLines = 1, overflow = TextOverflow.Ellipsis,
                            )
                        }
                        BasicTextField(
                            value = fieldText,
                            onValueChange = { new ->
                                // Return commits; the multi-line field would insert it.
                                if (new.contains("\n")) {
                                    fieldText = new.replace("\n", " ")
                                    commitField()
                                    return@BasicTextField
                                }
                                fieldText = new
                                // The chip shows the note as it is typed.
                                val e = editing
                                if (e is Editing.Region) {
                                    val i = regions.indexOfFirst { it.id == e.id }
                                    if (i >= 0) regions[i] = regions[i].copy(label = new.trim())
                                }
                            },
                            modifier = Modifier.fillMaxWidth().focusRequester(focus),
                            textStyle = IosFont.body.copy(color = Color.White),
                            cursorBrush = SolidColor(Color.White),
                            minLines = 1,
                            maxLines = 4,
                            keyboardOptions = KeyboardOptions(imeAction = ImeAction.Done),
                            keyboardActions = KeyboardActions(onDone = { commitField() }),
                        )
                    }
                    if (region != null) {
                        Box(
                            Modifier.size(30.dp).pressable { removeEditingRegion() }.semantics { contentDescription = "Remove this mark" },
                            contentAlignment = Alignment.Center,
                        ) { Sym("trash", IosFont.footnote.semibold, Color.White.copy(alpha = 0.7f)) }
                    }
                    Box(
                        Modifier.size(30.dp).clip(CircleShape).background(Theme.accent)
                            .pressable { commitField() }
                            .semantics { contentDescription = "Done" },
                        contentAlignment = Alignment.Center,
                    ) { Sym("checkmark", IosFont.footnote.bold, Theme.Palette.primaryForeground) }
                }
            }
        }
    }

    failure?.let { msg ->
        IosAlert("Couldn't send", msg, listOf(AlertButton("OK", AlertButton.Role.Cancel)), onDismiss = { failure = null })
    }
}

@Composable
private fun TopGlyph(symbol: String, description: String, enabled: Boolean, action: () -> Unit) {
    Box(
        Modifier.size(40.dp)
            .alpha(if (enabled) 1f else 0.4f)
            .floatingChrome(CircleShape)
            .pressable(enabled = enabled, onClick = action)
            .semantics { contentDescription = description },
        contentAlignment = Alignment.Center,
    ) { Sym(symbol, IosFont.body.semibold, Color.White) }
}

@Composable
private fun Chip(r: ImageAnnotation.Region, active: Boolean, onTap: () -> Unit) {
    val c = hexColor(r.colorHex) ?: Color.Red
    Row(
        Modifier.height(chipHeight.dp)
            .clip(CircleShape)
            .background(Color.Black.copy(alpha = 0.72f))
            .border(if (active) 1.5.dp else 1.dp, c.copy(alpha = if (active) 1f else 0.8f), CircleShape)
            .pressable(onClick = onTap)
            .padding(start = 3.dp, end = 5.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(Modifier.size(20.dp).clip(CircleShape).background(c), contentAlignment = Alignment.Center) {
            T("${r.index}", IosFont.caption2.bold, if (c.isLight) Color(0.07f, 0.07f, 0.07f) else Color.White)
        }
        T(
            r.label.ifEmpty { "Add a note" }, IosFont.footnote,
            if (r.label.isEmpty()) Color.White.copy(alpha = 0.45f) else Color.White,
            Modifier.padding(end = 4.dp).widthIn(max = 280.dp), maxLines = 1, overflow = TextOverflow.Ellipsis,
        )
    }
}

private fun DrawScope.drawMark(g: ImageAnnotation.Geometry, index: Int, color: Color, width: Float, radius: Float) {
    drawPath(ImageAnnotation.path(g, size), color, style = Stroke(width, cap = StrokeCap.Round, join = StrokeJoin.Round))
    ImageAnnotation.arrowHead(g, size, width)?.let { drawPath(it, color) }
    val c = ImageAnnotation.badgeCenter(g, size, radius)
    drawCircle(color, radius, c)
    drawCircle(Color.Black.copy(alpha = 0.35f), radius, c, style = Stroke(max(1.5f * density, radius * 0.12f)))
    drawIntoCanvas { canvas ->
        val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            textSize = radius * 1.25f
            textAlign = Paint.Align.CENTER
            this.color = if (color.isLight) Color(0.07f, 0.07f, 0.07f).toArgb() else android.graphics.Color.WHITE
        }
        val fm = paint.fontMetrics
        canvas.nativeCanvas.drawText("$index", c.x, c.y - (fm.ascent + fm.descent) / 2 + radius * 0.05f, paint)
    }
}

// MARK: - The instruction

/**
 * The message that goes with the flattened image: a tidy numbered list
 * for the reader, and the firm "edit this file" directive plus the source
 * path in a <system-reminder>, which both apps fold into a card. The same
 * shape the desktop sends (src/pages/LightboxWindow.tsx).
 */
object ImageEditInstruction {
    private class Strings(
        val directive: String,
        val sourcePathLabel: String,
        val visibleHeader: String,
        val overallLabel: String,
    ) {
        companion object {
            val current: Strings
                get() {
                    val lang = LocaleList.getDefault().get(0)?.toLanguageTag() ?: "en"
                    if (traditional(lang)) {
                        return Strings(
                            directive = "請直接編輯下面這張已標註的圖片（務必用影像編輯能力在原圖上修改，不要重新產生一張新圖）。",
                            sourcePathLabel = "要編輯的來源圖片本機路徑（請用它作為編輯輸入）：",
                            visibleHeader = "🖌️ 請按下面的標註修改這張圖片（編號對應圖上的區域）：",
                            overallLabel = "整體說明：",
                        )
                    }
                    if (lang.startsWith("zh")) {
                        return Strings(
                            directive = "请直接编辑下面这张已标注的图片（务必用图像编辑能力在原图上修改，不要重新生成一张新图）。",
                            sourcePathLabel = "要编辑的源图片本地路径（请用它作为编辑输入）：",
                            visibleHeader = "🖌️ 请按下面的标注修改这张图片（序号对应图上的区域）：",
                            overallLabel = "整体说明：",
                        )
                    }
                    if (lang.startsWith("ja")) {
                        return Strings(
                            directive = "この注釈付き画像を直接編集してください（元画像を画像編集で修正し、新しい画像を生成しないでください）。",
                            sourcePathLabel = "編集元画像のローカルパス（編集入力に使用）：",
                            visibleHeader = "🖌️ 下記の注釈に従ってこの画像を編集してください（番号は画像上の領域に対応）：",
                            overallLabel = "全体：",
                        )
                    }
                    if (lang.startsWith("ko")) {
                        return Strings(
                            directive = "주석이 표시된 이 이미지를 직접 편집해 주세요(원본에 이미지 편집 기능을 사용하고, 새 이미지를 생성하지 마세요).",
                            sourcePathLabel = "원본 이미지의 로컬 경로(편집 입력으로 사용하세요): ",
                            visibleHeader = "🖌️ 아래 표시에 따라 이 이미지를 편집해 주세요(번호는 이미지의 영역과 일치해요):",
                            overallLabel = "전체: ",
                        )
                    }
                    return Strings(
                        directive = "Please edit this annotated image directly (use image editing on the original — do NOT generate a new image).",
                        sourcePathLabel = "Local path of the source image (use it as the edit input): ",
                        visibleHeader = "🖌️ Please edit this image per the marks below (numbers match the regions on the image):",
                        overallLabel = "Overall: ",
                    )
                }
        }
    }

    private const val circled = "①②③④⑤⑥⑦⑧⑨⑩⑪⑫⑬⑭⑮⑯⑰⑱⑲⑳"

    /** The phone reads Traditional Chinese (Taiwan, Hong Kong, Macau). */
    private fun traditional(tag: String) = me.yetone.alma.support.L10n.isTraditional(java.util.Locale.forLanguageTag(tag))

    /** The marks and note as words for a message still being written, to an
     *  agent that may change code rather than the picture: no edit card,
     *  no instruction to edit the image itself. */
    fun draft(marks: List<ImageAnnotation.Result.Mark>, note: String): String {
        val lang = LocaleList.getDefault().get(0)?.toLanguageTag() ?: "en"
        val header = when {
            traditional(lang) -> "圖上的標註（編號對應圖中區域）："
            lang.startsWith("zh") -> "图上的标注（序号对应图中区域）："
            lang.startsWith("ja") -> "画像の注釈（番号は画像上の領域に対応）："
            lang.startsWith("ko") -> "이미지의 표시(번호는 영역과 일치해요):"
            else -> "Marks on the image (numbers match the regions):"
        }
        val lines = marks.map { m -> "${if (m.index in 1..20) circled[m.index - 1].toString() else "${m.index}."} ${m.label}" }
        val parts = mutableListOf<String>()
        if (lines.isNotEmpty()) parts.add((listOf(header) + lines).joinToString("\n"))
        if (note.isNotEmpty()) parts.add(note)
        return parts.joinToString("\n\n")
    }

    fun build(marks: List<ImageAnnotation.Result.Mark>, note: String, sourcePath: String?): String {
        val s = Strings.current
        val visible = mutableListOf<String>()
        val lines = marks.map { m -> "${if (m.index in 1..20) circled[m.index - 1].toString() else "${m.index}."} ${m.label}" }
        // Two trailing spaces keep each mark on its own line without a list.
        if (lines.isNotEmpty()) visible.add("**${s.visibleHeader}**\n\n" + lines.joinToString("  \n"))
        if (note.isNotEmpty()) visible.add(s.overallLabel + note)

        val card = linkedMapOf<String, Any?>(
            "r" to marks.map { linkedMapOf("i" to it.index, "c" to it.colorHex, "l" to it.label) },
        )
        if (note.isNotEmpty()) card["n"] = note
        val cardData = JsonValue.wrap(card).text

        val reminder = mutableListOf("alma-image-edit:$cardData", s.directive)
        if (!sourcePath.isNullOrEmpty()) reminder.add(s.sourcePathLabel + sourcePath)
        return visible.joinToString("\n\n") + "\n\n<system-reminder>\n" + reminder.joinToString("\n") + "\n</system-reminder>"
    }
}

/** The scope-free `AnimatedVisibility`, so a Column's overload can't capture it. */
@Composable
private fun Appear(
    visible: Boolean,
    enter: androidx.compose.animation.EnterTransition,
    exit: androidx.compose.animation.ExitTransition,
    modifier: Modifier = Modifier,
    content: @Composable androidx.compose.animation.AnimatedVisibilityScope.() -> Unit,
) = AnimatedVisibility(visible = visible, modifier = modifier, enter = enter, exit = exit, content = content)
