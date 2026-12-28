// A bot's own picture. The token is a face's with the picture's id after it,
// `f:<shape>:<expr>:<id>`, so an app that knows no pictures draws the face.
// The computer keeps the picture (/api/bots/pictures); its id is its hash, so
// what an id shows never changes. Twin of ios-native BotPicture.swift.
package me.yetone.alma.personal

import android.graphics.Bitmap
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.FilterQuality
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import me.yetone.alma.agents.LocalHerdrComputer
import me.yetone.alma.app.ConnectionStatus
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.Ambient
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.Theme
import me.yetone.alma.design.ambientFrames
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.ApiError
import me.yetone.alma.support.ImageCache
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import java.io.ByteArrayOutputStream
import kotlin.math.PI
import kotlin.math.sin

internal object BotPicture {
    /** The square's side, as the server keeps it. */
    const val SIDE = 320

    fun isId(s: String): Boolean = s.length == 32 && s.all { it in '0'..'9' || it in 'a'..'f' }

    fun path(id: String): String = "/api/bots/pictures/$id"

    /** The middle square of a photo, small enough to send over any line.
     *  Null when it isn't a picture. */
    fun square(data: ByteArray): ByteArray? {
        // A screen this small still leaves the middle of a wide photo its pixels.
        val whole = ImageCache.decode(data, SIDE * 4 to SIDE * 4) ?: return null
        val cut = minOf(whole.width, whole.height)
        val middle = Bitmap.createBitmap(whole, (whole.width - cut) / 2, (whole.height - cut) / 2, cut, cut)
        val small = ImageCache.shrink(middle, SIDE)
        val format = if (small.hasAlpha()) Bitmap.CompressFormat.PNG else Bitmap.CompressFormat.JPEG
        return ByteArrayOutputStream().also { small.compress(format, 88, it) }.toByteArray()
    }
}

/** Keeps a bot's picture on the computer; its id goes into the avatar. */
internal suspend fun AlmaApi.saveBotPicture(data: ByteArray): String {
    val r = backend.post("/api/bots/pictures", JsonValue.of("data" to java.util.Base64.getEncoder().encodeToString(data)))
    if (r.status == 404 || r.status == 405) {
        throw ApiError(r.status, L10n.tr("Update Alma on your computer to give a bot a picture."))
    }
    val id = check(r).json?.get("id")?.string
    if (id == null || !BotPicture.isId(id)) throw ApiError(500, L10n.tr("Couldn't save"))
    return id
}

/**
 * The picture in a circle: a quiet disc while it comes, the bot's face when it
 * can't be had. A picture shows its mood with a dot on the rim, where a face
 * has its badge.
 */
@Composable
internal fun BotPictureCircle(id: String, size: Dp, mood: BotMood, modifier: Modifier = Modifier, face: @Composable () -> Unit) {
    val app = LocalApp.current
    val computer = LocalHerdrComputer.current
    val api = app?.api(computer)
    val scope = api?.scope ?: computer ?: app?.pairing?.id
    val url = BotPicture.path(id)
    var loaded by remember(id) { mutableStateOf<Bitmap?>(null) }
    var missing by remember(id) { mutableStateOf(false) }
    val image = loaded ?: ImageCache.cached(url, scope)

    // Asked again when the computer is back.
    val online = app?.status == ConnectionStatus.Online
    LaunchedEffect(id, scope, api != null, online) {
        if (loaded != null) return@LaunchedEffect
        if (api == null) {
            missing = app == null
            return@LaunchedEffect
        }
        for (wait in longArrayOf(0, 1_000, 4_000)) {
            if (wait > 0) {
                missing = true
                delay(wait)
            }
            when (val outcome = ImageCache.load(url, api)) {
                is ImageCache.LoadOutcome.Loaded -> {
                    loaded = outcome.bitmap
                    return@LaunchedEffect
                }
                ImageCache.LoadOutcome.Retryable -> Unit
                ImageCache.LoadOutcome.NotFound, ImageCache.LoadOutcome.Permanent -> {
                    missing = true
                    return@LaunchedEffect
                }
            }
        }
    }

    if (image == null) {
        if (missing) face()
        else Box(modifier.size(size).clip(CircleShape).background(Theme.Text.primary.copy(alpha = 0.06f)))
        return
    }
    Box(modifier.size(size)) {
        val shown = remember(image) { image.asImageBitmap() }
        Image(
            shown,
            contentDescription = null,
            contentScale = ContentScale.Crop,
            filterQuality = FilterQuality.High,
            modifier = Modifier.fillMaxSize().alpha(if (mood == BotMood.SLEEP) 0.55f else 1f).clip(CircleShape),
        )
        when (mood) {
            BotMood.IDLE, BotMood.SLEEP -> Unit
            BotMood.NOTIFY -> MoodDot(BotLive.badgeColor, breathes = false)
            BotMood.ERROR -> MoodDot(Theme.Text.destructive, breathes = false)
            BotMood.THINKING -> MoodDot(Theme.Text.primary, breathes = true)
        }
    }
}

@Composable
private fun MoodDot(color: Color, breathes: Boolean) {
    val still = LocalReduceMotion.current
    val ring = Theme.Surface.background
    var phase by remember { mutableFloatStateOf(0.25f) }
    if (breathes && !still) {
        val shown = me.yetone.alma.design.rememberOnScreen()
        LaunchedEffect(Unit) {
            ambientFrames(shown, Ambient.Fade) { phase = (it % 1_600_000_000L) / 1.6e9f }
        }
    }
    Canvas(Modifier.fillMaxSize()) {
        val r = maxOf(2.5.dp.toPx(), size.width * 0.14f)
        val at = Offset(size.width * 0.86f, size.height * 0.14f)
        drawCircle(ring, r + maxOf(1.dp.toPx(), size.width * 0.05f), at)
        drawCircle(color, r, at, alpha = if (breathes) 0.65f + 0.35f * sin(phase * 2 * PI).toFloat() else 1f)
    }
}
