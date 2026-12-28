// Sheets of bubble wrap popped to the last bubble, kept to look back on
// (iOS: BubbleKeepsakes in Agents/BubbleWrap.swift).
package me.yetone.alma.agents

import android.graphics.Bitmap
import android.graphics.Canvas as ACanvas
import android.graphics.RectF
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.CubicBezierEasing
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.itemsIndexed
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext
import me.yetone.alma.design.*
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import java.text.DateFormat
import java.util.Date
import java.util.Locale

/** The grid, the seed every bubble's crinkles come from and the day: all
 *  it takes to draw a sheet again just as it was left. */
internal data class KeptSheet(val cols: Int, val rows: Int, val seed: Long, val at: Long)

internal object BubbleKeepsakes {
    const val KEY = "agentGames.bubbles.kept"

    fun load(): List<KeptSheet> = Defaults.json(KEY)?.array?.mapNotNull { v ->
        val cols = v["cols"]?.int ?: return@mapNotNull null
        val rows = v["rows"]?.int ?: return@mapNotNull null
        val seed = v["seed"]?.long ?: return@mapNotNull null
        KeptSheet(cols, rows, seed, v["at"]?.long ?: 0L)
    } ?: emptyList()

    private fun store(all: List<KeptSheet>) {
        Defaults.setJson(KEY, JsonValue.wrap(all.map { mapOf("cols" to it.cols, "rows" to it.rows, "seed" to it.seed.toDouble(), "at" to it.at.toDouble()) }))
    }

    /** Adds a sheet, once: false when it's already kept. */
    fun keep(s: KeptSheet): Boolean {
        val all = load()
        if (all.any { it.seed == s.seed }) return false
        store(all + s)
        return true
    }

    /** ALMA_DEV_BUBBLES=kept: a few sheets kept already, for a still. */
    fun devFill() {
        if (DevFlags.env("ALMA_DEV_BUBBLES")?.contains("kept") != true) return
        val g = SeededRandom(7)
        val day = 86_400_000L
        store((0 until 5).map { k -> KeptSheet(8, 13, (g.next() * 1e15).toLong() + 1, System.currentTimeMillis() - day * (5 - k) * 3) })
    }

    fun day(at: Long): String =
        DateFormat.getDateInstance(DateFormat.MEDIUM, when (L10n.lang) { "zh" -> L10n.chineseLocale; "ko" -> Locale.KOREA; else -> Locale.US }).format(Date(at))

    fun caption(i: Int, s: KeptSheet): String = L10n.tr("Sheet ${i + 1}") + " · " + day(s.at)

    private val pictures = HashMap<String, ImageBitmap>()

    /** The sheet as it was left: every bubble burst, over its backing. */
    @Synchronized
    fun picture(s: KeptSheet, art: BubbleArt, scale: Float): ImageBitmap {
        val key = "${s.seed}-${s.cols}x${s.rows}-${System.identityHashCode(art)}-$scale"
        pictures[key]?.let { return it }
        if (pictures.size > 64) pictures.clear()
        val r = BubbleFilmState.RADIUS; val pitch = 2 * r + BubbleFilmState.GAP; val rowH = pitch * 0.866f
        val used = (s.cols - 1) * pitch + pitch / 2 + 2 * r
        val w = used + 12; val h = (s.rows - 1) * rowH + 2 * r + 12
        val bmp = Bitmap.createBitmap((w * scale).toInt().coerceAtLeast(1), (h * scale).toInt().coerceAtLeast(1), Bitmap.Config.ARGB_8888)
        val c = ACanvas(bmp)
        // The backing's dots are drawn at the art's density; scale to it.
        c.save(); c.scale(scale / art.density, scale / art.density)
        c.drawRect(0f, 0f, w * art.density, h * art.density, art.backing)
        c.restore()
        val box = BubbleArt.BOX * scale
        val dst = RectF()
        for (j in 0 until s.rows) for (i in 0 until s.cols) {
            val k = j * s.cols + i
            val img = art.popped((s.seed xor (k.toLong() * -0x61c8864680b583ebL)) ushr 7) ?: continue
            val x = (6 + r + i * pitch + (if (j % 2 == 1) pitch / 2 else 0f)) * scale
            val y = (6 + r + j * rowH) * scale
            dst.set(x - box / 2, y - box / 2, x + box / 2, y + box / 2)
            c.drawBitmap(img, null, dst, art.paint)
        }
        return bmp.asImageBitmap().also { pictures[key] = it }
    }
}

/** The kept sheets, newest first; one tapped opens large. */
@Composable
internal fun BubbleKeepsakesView(kept: List<KeptSheet>, viewing: Int?, onOpen: (Int) -> Unit, modifier: Modifier = Modifier) {
    val density = LocalDensity.current.density
    val dark = LocalDark.current
    val reduce = LocalReduceMotion.current
    var art by remember { mutableStateOf(BubbleArt.cached(dark, density)) }
    LaunchedEffect(dark, density) {
        art = BubbleArt.cached(dark, density) ?: withContext(Dispatchers.Default) { BubbleArt.make(dark, density) }
    }
    Box(modifier.fillMaxSize().background(Theme.Surface.background)) {
        val a = art ?: return@Box
        val open = viewing?.takeIf { it in kept.indices }
        if (open != null) {
            val pic = BubbleKeepsakes.picture(kept[open], a, density)
            Box(Modifier.fillMaxSize().padding(12.dp), contentAlignment = Alignment.Center) {
                Image(
                    pic, null,
                    Modifier.aspectRatio(pic.width.toFloat() / pic.height).clip(RoundedCornerShape(12.dp)).testTag("bubbleKeepsakeLarge"),
                    contentScale = ContentScale.Fit,
                )
            }
        } else {
            val order = kept.indices.reversed().toList()
            LazyVerticalGrid(
                GridCells.Adaptive(136.dp), Modifier.fillMaxSize(),
                contentPadding = PaddingValues(14.dp),
                horizontalArrangement = Arrangement.spacedBy(14.dp), verticalArrangement = Arrangement.spacedBy(20.dp),
            ) {
                itemsIndexed(order, key = { _, i -> kept[i].seed }) { k, i ->
                    // They come onto the shelf one after another.
                    val shown = remember { Animatable(0f) }
                    LaunchedEffect(Unit) {
                        delay(16L + minOf(k, 12) * 25L)
                        shown.animateTo(1f, tween(220, easing = CubicBezierEasing(0.23f, 1f, 0.32f, 1f)))
                    }
                    Column(
                        Modifier.fillMaxWidth()
                            .graphicsLayer { alpha = shown.value; translationY = if (reduce) 0f else (1 - shown.value) * 6 * density }
                            .pressable { Haptics.selection(); onOpen(i) }.testTag("bubbleKeepsake"),
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Image(
                            BubbleKeepsakes.picture(kept[i], a, density / 2), null,
                            Modifier.fillMaxWidth().clip(RoundedCornerShape(10.dp)),
                            contentScale = ContentScale.FillWidth,
                        )
                        Column(horizontalAlignment = Alignment.CenterHorizontally) {
                            T("Sheet ${i + 1}", IosFont.footnote.semibold, Theme.Text.primary, maxLines = 1)
                            T(BubbleKeepsakes.day(kept[i].at), IosFont.caption.copy(fontFeatureSettings = "tnum"), Theme.Text.tertiary, maxLines = 1)
                        }
                    }
                }
            }
        }
    }
}
