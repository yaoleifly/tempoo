// Minimalist geometric bot avatar system (12 shapes × 8 expressions + blink,
// 12 quiet low-saturation colors). Port of ios-native/Alma/Personal/BotAvatar.swift
// and desktop-native/internal/app/bots_avatar.go. Stored in `avatar` as
// `f:<shape>:<expr>` (<= 16 ASCII bytes); non-`f:` values render as custom
// emoji/glyphs in a quiet monochrome badge.

package me.yetone.alma.personal

import android.net.Uri
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.spring
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.withTransform
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.*
import me.yetone.alma.networking.ApiError
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.L10n
import kotlin.random.Random

enum class BotAvatarShape(
    val id: String,
    val label: String,
    val eyeY: Float,
    val eyeScale: Float,
) {
    ORB("orb", "Orb", 16.0f, 1.0f),
    SQUIRCLE("squircle", "Squircle", 16.0f, 1.0f),
    PEBBLE("pebble", "Pebble", 16.8f, 1.0f),
    PILL("pill", "Pill", 15.0f, 0.94f),
    BEAN("bean", "Bean", 16.0f, 0.96f),
    DOME("dome", "Dome", 17.6f, 0.98f),
    EGG("egg", "Egg", 17.3f, 0.94f),
    DROP("drop", "Drop", 19.1f, 0.90f),
    CLOUD("cloud", "Cloud", 18.0f, 0.92f),
    HEX("hex", "Hex", 16.0f, 0.96f),
    DIAMOND("diamond", "Diamond", 16.0f, 0.88f),
    SHIELD("shield", "Shield", 14.8f, 0.96f);

    fun buildPath(): Path = Path().also { path ->
        trace(object : BotPathSink {
            override fun moveTo(x: Float, y: Float) = path.moveTo(x, y)
            override fun lineTo(x: Float, y: Float) = path.lineTo(x, y)
            override fun cubicTo(x1: Float, y1: Float, x2: Float, y2: Float, x3: Float, y3: Float) = path.cubicTo(x1, y1, x2, y2, x3, y3)
            override fun close() = path.close()
        })
    }

    /** Draws the silhouette, in the 32×32 space, into p. */
    fun trace(p: BotPathSink): Unit = with(p) {
        when (this@BotAvatarShape) {
            ORB -> {
                moveTo(16f, 3.6f)
                cubicTo(22.85f, 3.6f, 28.4f, 9.15f, 28.4f, 16f)
                cubicTo(28.4f, 22.85f, 22.85f, 28.4f, 16f, 28.4f)
                cubicTo(9.15f, 28.4f, 3.6f, 22.85f, 3.6f, 16f)
                cubicTo(3.6f, 9.15f, 9.15f, 3.6f, 16f, 3.6f)
            }
            SQUIRCLE -> {
                moveTo(16f, 3.8f)
                cubicTo(24.8f, 3.8f, 28.2f, 7.2f, 28.2f, 16f)
                cubicTo(28.2f, 24.8f, 24.8f, 28.2f, 16f, 28.2f)
                cubicTo(7.2f, 28.2f, 3.8f, 24.8f, 3.8f, 16f)
                cubicTo(3.8f, 7.2f, 7.2f, 3.8f, 16f, 3.8f)
            }
            PEBBLE -> {
                moveTo(16f, 5.6f)
                cubicTo(23.6f, 5.6f, 29.4f, 10.2f, 29.4f, 17.0f)
                cubicTo(29.4f, 23.4f, 24.8f, 27.2f, 16f, 27.2f)
                cubicTo(7.2f, 27.2f, 2.6f, 23.4f, 2.6f, 17.0f)
                cubicTo(2.6f, 10.2f, 8.4f, 5.6f, 16f, 5.6f)
            }
            PILL -> {
                moveTo(16f, 3.0f)
                cubicTo(21.41f, 3.0f, 25.8f, 7.39f, 25.8f, 12.8f)
                lineTo(25.8f, 19.2f)
                cubicTo(25.8f, 24.61f, 21.41f, 29.0f, 16f, 29.0f)
                cubicTo(10.59f, 29.0f, 6.2f, 24.61f, 6.2f, 19.2f)
                lineTo(6.2f, 12.8f)
                cubicTo(6.2f, 7.39f, 10.59f, 3.0f, 16f, 3.0f)
            }
            BEAN -> {
                moveTo(12.4f, 6.6f)
                lineTo(19.6f, 6.6f)
                cubicTo(24.8f, 6.6f, 29.0f, 10.8f, 29.0f, 16.0f)
                cubicTo(29.0f, 21.2f, 24.8f, 25.4f, 19.6f, 25.4f)
                lineTo(12.4f, 25.4f)
                cubicTo(7.2f, 25.4f, 3.0f, 21.2f, 3.0f, 16.0f)
                cubicTo(3.0f, 10.8f, 7.2f, 6.6f, 12.4f, 6.6f)
            }
            DOME -> {
                moveTo(16f, 3.8f)
                cubicTo(22.96f, 3.8f, 28.4f, 9.24f, 28.4f, 16.2f)
                lineTo(28.4f, 23.4f)
                cubicTo(28.4f, 26.2f, 26.2f, 28.2f, 23.4f, 28.2f)
                lineTo(8.6f, 28.2f)
                cubicTo(5.8f, 28.2f, 3.6f, 26.2f, 3.6f, 23.4f)
                lineTo(3.6f, 16.2f)
                cubicTo(3.6f, 9.24f, 9.04f, 3.8f, 16f, 3.8f)
            }
            EGG -> {
                moveTo(16f, 3.2f)
                cubicTo(21.8f, 3.2f, 27.0f, 10.6f, 27.0f, 18.2f)
                cubicTo(27.0f, 24.6f, 22.4f, 28.8f, 16f, 28.8f)
                cubicTo(9.6f, 28.8f, 5.0f, 24.6f, 5.0f, 18.2f)
                cubicTo(5.0f, 10.6f, 10.2f, 3.2f, 16f, 3.2f)
            }
            DROP -> {
                moveTo(16f, 3.6f)
                cubicTo(17.8f, 3.6f, 27.2f, 12.4f, 27.2f, 19.2f)
                cubicTo(27.2f, 24.9f, 22.4f, 28.8f, 16f, 28.8f)
                cubicTo(9.6f, 28.8f, 4.8f, 24.9f, 4.8f, 19.2f)
                cubicTo(4.8f, 12.4f, 14.2f, 3.6f, 16f, 3.6f)
            }
            CLOUD -> {
                moveTo(16f, 5.8f)
                cubicTo(19.9f, 5.8f, 22.9f, 8.4f, 23.4f, 12.0f)
                cubicTo(26.8f, 12.3f, 29.2f, 14.9f, 29.2f, 18.4f)
                cubicTo(29.2f, 22.4f, 26.2f, 25.4f, 22.0f, 25.4f)
                lineTo(10.0f, 25.4f)
                cubicTo(5.8f, 25.4f, 2.8f, 22.4f, 2.8f, 18.4f)
                cubicTo(2.8f, 14.9f, 5.2f, 12.3f, 8.6f, 12.0f)
                cubicTo(9.1f, 8.4f, 12.1f, 5.8f, 16f, 5.8f)
            }
            HEX -> {
                moveTo(13.6f, 4.2f)
                cubicTo(15.1f, 3.3f, 16.9f, 3.3f, 18.4f, 4.2f)
                lineTo(25.6f, 8.4f)
                cubicTo(27.1f, 9.3f, 28.0f, 10.9f, 28.0f, 12.6f)
                lineTo(28.0f, 19.4f)
                cubicTo(28.0f, 21.1f, 27.1f, 22.7f, 25.6f, 23.6f)
                lineTo(18.4f, 27.8f)
                cubicTo(16.9f, 28.7f, 15.1f, 28.7f, 13.6f, 27.8f)
                lineTo(6.4f, 23.6f)
                cubicTo(4.9f, 22.7f, 4.0f, 21.1f, 4.0f, 19.4f)
                lineTo(4.0f, 12.6f)
                cubicTo(4.0f, 10.9f, 4.9f, 9.3f, 6.4f, 8.4f)
            }
            DIAMOND -> {
                moveTo(16f, 3.4f)
                cubicTo(19.6f, 3.4f, 28.6f, 12.4f, 28.6f, 16.0f)
                cubicTo(28.6f, 19.6f, 19.6f, 28.6f, 16.0f, 28.6f)
                cubicTo(12.4f, 28.6f, 3.4f, 19.6f, 3.4f, 16.0f)
                cubicTo(3.4f, 12.4f, 12.4f, 3.4f, 16f, 3.4f)
            }
            SHIELD -> {
                moveTo(16f, 3.6f)
                cubicTo(20.8f, 3.6f, 25.0f, 4.6f, 26.8f, 5.6f)
                cubicTo(27.8f, 6.2f, 28.2f, 7.2f, 28.2f, 8.4f)
                lineTo(28.2f, 15.4f)
                cubicTo(28.2f, 22.2f, 22.8f, 26.8f, 17.6f, 28.4f)
                cubicTo(16.6f, 28.7f, 15.4f, 28.7f, 14.4f, 28.4f)
                cubicTo(9.2f, 26.8f, 3.8f, 22.2f, 3.8f, 15.4f)
                lineTo(3.8f, 8.4f)
                cubicTo(3.8f, 7.2f, 4.2f, 6.2f, 5.2f, 5.6f)
                cubicTo(7.0f, 4.6f, 11.2f, 3.6f, 16f, 3.6f)
            }
        }
        close()
    }

    companion object {
        fun byId(id: String): BotAvatarShape? = entries.firstOrNull { it.id == id }
    }
}

enum class BotAvatarExpr(val id: String, val label: String) {
    CALM("calm", "Calm"),
    HAPPY("happy", "Happy"),
    WINK("wink", "Wink"),
    KEEN("keen", "Keen"),
    FOCUS("focus", "Focus"),
    WOW("wow", "Wide"),
    DOZE("doze", "Sleepy"),
    CURIO("curio", "Curious");

    companion object {
        fun byId(id: String): BotAvatarExpr? = entries.firstOrNull { it.id == id }
    }
}

data class BotAvatarColor(val id: String, val hex: String)

internal const val BOT_AVATAR_DEFAULT_HEX = "#52647a"

internal val BOT_AVATAR_PALETTE = listOf(
    BotAvatarColor("ink", "#1f1f23"),
    BotAvatarColor("stone", "#6b6b70"),
    BotAvatarColor("cream", "#eceae4"),
    BotAvatarColor("slate", "#52647a"),
    BotAvatarColor("indigo", "#565e8a"),
    BotAvatarColor("sage", "#527966"),
    BotAvatarColor("teal", "#447478"),
    BotAvatarColor("ochre", "#a8844c"),
    BotAvatarColor("terra", "#a86452"),
    BotAvatarColor("rose", "#9a6374"),
    BotAvatarColor("plum", "#735f84"),
    BotAvatarColor("umber", "#7c6352"),
)

data class BotAvatarSpec(
    val shape: BotAvatarShape,
    val expr: BotAvatarExpr,
    val custom: String = "",
    /** The id of the bot's own picture (BotPicture.kt); the face stands in
     *  for it where it can't be shown. */
    val picture: String = "",
) {
    val isFace: Boolean get() = custom.isEmpty()
    val token: String get() = when {
        !isFace -> custom
        picture.isEmpty() -> "f:${shape.id}:${expr.id}"
        else -> "f:${shape.id}:${expr.id}:$picture"
    }

    companion object {
        fun fnv1a(s: String): UInt {
            var h = 2166136261u
            for (b in s.encodeToByteArray()) {
                h = h xor b.toUByte().toUInt()
                h *= 16777619u
            }
            return h
        }

        fun defaultShape(seed: String): BotAvatarShape {
            if (seed.isEmpty()) return BotAvatarShape.ORB
            val all = BotAvatarShape.entries
            return all[(fnv1a(seed) % all.size.toUInt()).toInt()]
        }

        fun resolve(avatar: String?, seed: String): BotAvatarSpec {
            val s = avatar?.trim().orEmpty()
            if (s.isEmpty()) return BotAvatarSpec(defaultShape(seed), BotAvatarExpr.CALM)
            if (s.startsWith("f:")) {
                val parts = s.drop(2).split(':')
                val sh = parts.getOrNull(0)?.let(BotAvatarShape::byId) ?: defaultShape(seed)
                val ex = parts.getOrNull(1)?.let(BotAvatarExpr::byId) ?: BotAvatarExpr.CALM
                val picture = if (parts.size == 3 && BotPicture.isId(parts[2])) parts[2] else ""
                return BotAvatarSpec(sh, ex, picture = picture)
            }
            return BotAvatarSpec(BotAvatarShape.ORB, BotAvatarExpr.CALM, s)
        }
    }
}

private val botShapePaths: Map<BotAvatarShape, Path> by lazy {
    BotAvatarShape.entries.associateWith { it.buildPath() }
}

private fun parseBotHex(hexStr: String?): Color? {
    var clean = hexStr?.trim()?.removePrefix("#").orEmpty()
    if (clean.length == 3) clean = clean.map { "$it$it" }.joinToString("")
    if (clean.length == 8) clean = clean.take(6)
    if (clean.length != 6) return null
    val rgb = clean.toLongOrNull(16) ?: return null
    return hex(rgb)
}

internal fun botLuminance(c: Color): Float = 0.299f * c.red + 0.587f * c.green + 0.114f * c.blue

internal fun botFaceBodyColor(hexStr: String?): Color =
    parseBotHex(hexStr) ?: parseBotHex(BOT_AVATAR_DEFAULT_HEX)!!

@Composable
internal fun botReadableTint(hexStr: String?): Color {
    val c = parseBotHex(hexStr) ?: return Theme.Text.primary
    val lum = botLuminance(c)
    val dark = LocalDark.current
    if (dark && lum < 0.30f) return Theme.Text.primary
    if (!dark && lum > 0.72f) return Theme.Text.primary
    return c
}

private fun DrawScope.drawBotFace(
    shape: BotAvatarShape,
    expr: BotAvatarExpr,
    blink: Boolean,
    colorHex: String?,
    dark: Boolean,
    arcPath: Path,
) {
    val body = botFaceBodyColor(colorHex)
    val lum = botLuminance(body)
    val path = botShapePaths.getValue(shape)
    val s = minOf(size.width, size.height) / 32f
    withTransform({ scale(s, s, Offset.Zero) }) {
        drawPath(path, body)
        if (!dark && lum > 0.80f) {
            drawPath(path, Color(0x381F1F23), style = Stroke(width = 1.2f))
        } else if (dark && lum < 0.22f) {
            drawPath(path, Color(0x57FAF9F6), style = Stroke(width = 1.2f))
        }
        val eye = if (lum > 0.62f) Color(0xFF1F1F23) else Color(0xFFFAF9F6)
        drawBotEyes(shape, expr, blink, 0f, 0f, eye, arcPath)
    }
}

/** Draws expr's eyes (blink: shut) looking (gx, gy) off centre, in the 32×32 space. */
internal fun DrawScope.drawBotEyes(
    shape: BotAvatarShape,
    expr: BotAvatarExpr,
    blink: Boolean,
    gx: Float,
    gy: Float,
    eye: Color,
    arcPath: Path,
) {
        withTransform({
            translate(left = 16f + gx, top = shape.eyeY + gy)
            scale(shape.eyeScale, shape.eyeScale, Offset.Zero)
        }) {
            fun pill(x: Float, y: Float, w: Float, h: Float, r: Float) {
                drawRoundRect(eye, Offset(x, y), Size(w, h), CornerRadius(r, r))
            }
            fun dot(cx: Float, cy: Float, r: Float) {
                drawCircle(eye, r, Offset(cx, cy))
            }
            fun arc(x0: Float, y0: Float, x1: Float, y1: Float, x2: Float, y2: Float, x3: Float, y3: Float, w: Float) {
                arcPath.reset()
                arcPath.moveTo(x0, y0)
                arcPath.cubicTo(x1, y1, x2, y2, x3, y3)
                drawPath(arcPath, eye, style = Stroke(width = w, cap = StrokeCap.Round))
            }
            if (blink) {
                pill(-6.0f, -0.65f, 3.8f, 1.3f, 0.65f)
                pill(2.2f, -0.65f, 3.8f, 1.3f, 0.65f)
                return@withTransform
            }
            when (expr) {
                BotAvatarExpr.CALM -> {
                    pill(-5.55f, -3.1f, 2.7f, 6.2f, 1.35f)
                    pill(2.85f, -3.1f, 2.7f, 6.2f, 1.35f)
                }
                BotAvatarExpr.HAPPY -> {
                    arc(-6.4f, 1.1f, -5.4f, -1.9f, -3.0f, -1.9f, -2.0f, 1.1f, 2.4f)
                    arc(2.0f, 1.1f, 3.0f, -1.9f, 5.4f, -1.9f, 6.4f, 1.1f, 2.4f)
                }
                BotAvatarExpr.WINK -> {
                    pill(-5.55f, -3.1f, 2.7f, 6.2f, 1.35f)
                    arc(2.0f, 1.0f, 3.0f, -1.9f, 5.4f, -1.9f, 6.4f, 1.0f, 2.4f)
                }
                BotAvatarExpr.KEEN -> {
                    pill(-4.15f, -4.1f, 2.7f, 6.6f, 1.35f)
                    pill(3.95f, -4.1f, 2.7f, 6.6f, 1.35f)
                }
                BotAvatarExpr.FOCUS -> {
                    pill(-6.4f, -1.15f, 4.4f, 2.3f, 1.15f)
                    pill(2.0f, -1.15f, 4.4f, 2.3f, 1.15f)
                }
                BotAvatarExpr.WOW -> {
                    dot(-4.45f, 0f, 2.55f)
                    dot(4.45f, 0f, 2.55f)
                }
                BotAvatarExpr.DOZE -> {
                    arc(-6.4f, -0.4f, -5.3f, 2.0f, -3.1f, 2.0f, -2.0f, -0.4f, 2.2f)
                    arc(2.0f, -0.4f, 3.1f, 2.0f, 5.3f, 2.0f, 6.4f, -0.4f, 2.2f)
                }
                BotAvatarExpr.CURIO -> {
                    pill(-5.6f, -3.8f, 2.7f, 7.2f, 1.35f)
                    dot(4.35f, 0.4f, 1.95f)
                }
            }
        }
}


@Composable
fun BotAvatarCircle(
    avatar: String?,
    colorHex: String?,
    size: Dp = 24.dp,
    seed: String = "",
    speaking: Boolean = false,
    forceBlink: Boolean = false,
    modifier: Modifier = Modifier,
    mood: BotMood? = null,
) {
    val spec = remember(avatar, seed) { BotAvatarSpec.resolve(avatar, seed) }
    val dark = LocalDark.current
    if (!spec.isFace) {
        Box(
            modifier
                .size(size)
                .clip(CircleShape)
                .background(Theme.Text.primary.copy(alpha = 0.06f))
                .border(0.75.dp, Theme.Text.primary.copy(alpha = 0.14f), CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            T(
                spec.custom,
                sysFont((size.value * 0.54f).toInt().coerceAtLeast(10), FontWeight.SemiBold),
                Theme.Text.primary,
                maxLines = 1,
            )
        }
        return
    }
    val shownMood = mood ?: if (speaking) BotMood.THINKING else BotMood.IDLE
    val face: @Composable () -> Unit = {
        if (forceBlink) {
            val arcPath = remember { Path() }
            Canvas(modifier.size(size)) {
                drawBotFace(spec.shape, spec.expr, true, colorHex, dark, arcPath)
            }
        } else {
            BotLiveFace(spec, botFaceBodyColor(colorHex), size, shownMood, modifier)
        }
    }
    if (spec.picture.isEmpty()) face() else BotPictureCircle(spec.picture, size, shownMood, modifier, face)
}

private enum class BotAvatarMode(val label: String) { FACE("Geometric"), EMOJI("Emoji"), PICTURE("Photo") }

@Composable
internal fun BotAvatarPicker(
    avatar: String,
    onAvatarChange: (String) -> Unit,
    color: String,
    onColorChange: (String) -> Unit,
    seed: String,
) {
    val dark = LocalDark.current
    val initialSpec = remember(seed) { BotAvatarSpec.resolve(avatar, seed) }
    var mode by remember(seed) {
        mutableStateOf(
            when {
                !initialSpec.isFace -> BotAvatarMode.EMOJI
                initialSpec.picture.isNotEmpty() -> BotAvatarMode.PICTURE
                else -> BotAvatarMode.FACE
            },
        )
    }
    var lastShape by remember(seed) { mutableStateOf(initialSpec.shape) }
    var lastExpr by remember(seed) { mutableStateOf(initialSpec.expr) }
    var lastEmoji by remember(seed) { mutableStateOf(if (mode == BotAvatarMode.EMOJI) avatar.trim() else "") }
    var lastPicture by remember(seed) { mutableStateOf(initialSpec.picture) }
    var saving by remember { mutableStateOf(false) }
    var pictureError by remember(seed) { mutableStateOf<String?>(null) }
    val app = LocalApp.current
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val change by rememberUpdatedState(onAvatarChange)

    fun show(picture: String) = change(BotAvatarSpec(lastShape, lastExpr, picture = picture).token)

    suspend fun use(uri: Uri) {
        pictureError = null
        saving = true
        try {
            val square = withContext(Dispatchers.IO) {
                runCatching { context.contentResolver.openInputStream(uri)?.use { it.readBytes() }?.let(BotPicture::square) }.getOrNull()
            }
            if (square == null) {
                pictureError = L10n.tr("This picture can't be read")
                return
            }
            val api = app?.api ?: throw ApiError(0, L10n.tr("Not connected"))
            val id = api.saveBotPicture(square)
            lastPicture = id
            // Something else may have been chosen while it was on its way.
            if (mode == BotAvatarMode.PICTURE) show(id)
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: Throwable) {
            pictureError = e.message ?: L10n.tr("Couldn't save")
        } finally {
            saving = false
        }
    }

    val photo = rememberLauncherForActivityResult(ActivityResultContracts.PickVisualMedia()) { uri ->
        if (uri != null) scope.launch { use(uri) }
    }
    fun choosePhoto() = photo.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly))

    var blinkSeq by remember { mutableIntStateOf(0) }
    var blinking by remember { mutableStateOf(false) }
    var pressedPop by remember { mutableStateOf(false) }

    LaunchedEffect(blinkSeq) {
        if (blinkSeq == 0) return@LaunchedEffect
        blinking = true
        pressedPop = true
        delay(85)
        pressedPop = false
        delay(65)
        blinking = false
    }

    val popScale by animateFloatAsState(
        targetValue = if (pressedPop) 0.92f else 1f,
        animationSpec = spring(dampingRatio = 0.52f, stiffness = 600f),
        label = "avatarPop",
    )

    val activeColor = color.trim().ifEmpty { BOT_AVATAR_DEFAULT_HEX }
    val spec = remember(avatar, seed) { BotAvatarSpec.resolve(avatar, seed) }
    val arcPath = remember { Path() }

    Column(
        Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 14.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Box(
                Modifier
                    .size(56.dp)
                    .clip(RoundedCornerShape(14.dp))
                    .background(Theme.Text.primary.copy(alpha = 0.04f))
                    .border(0.75.dp, Theme.Palette.border, RoundedCornerShape(14.dp))
                    .clickable(remember { MutableInteractionSource() }, null) {
                        Haptics.selection()
                        blinkSeq++
                    },
                contentAlignment = Alignment.Center,
            ) {
                BotAvatarCircle(
                    avatar = avatar,
                    colorHex = activeColor,
                    size = 42.dp,
                    seed = seed,
                    forceBlink = blinking,
                    modifier = Modifier.graphicsLayer { scaleX = popScale; scaleY = popScale },
                )
            }
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                SegmentedPicker(
                    options = BotAvatarMode.entries,
                    selection = mode,
                    label = { it.label },
                    onSelect = { next ->
                        mode = next
                        when (next) {
                            BotAvatarMode.FACE -> show("")
                            BotAvatarMode.EMOJI -> onAvatarChange(lastEmoji)
                            BotAvatarMode.PICTURE -> if (lastPicture.isEmpty()) choosePhoto() else show(lastPicture)
                        }
                    },
                )
                Row(
                    Modifier
                        .clip(CircleShape)
                        .background(Theme.Text.primary.copy(alpha = 0.06f))
                        .border(0.75.dp, Theme.Palette.border, CircleShape)
                        .clickable(remember { MutableInteractionSource() }, null) {
                            Haptics.selection()
                            val sh = BotAvatarShape.entries[Random.nextInt(BotAvatarShape.entries.size)]
                            val ex = BotAvatarExpr.entries[Random.nextInt(BotAvatarExpr.entries.size)]
                            val sw = BOT_AVATAR_PALETTE[Random.nextInt(BOT_AVATAR_PALETTE.size)]
                            mode = BotAvatarMode.FACE
                            lastShape = sh
                            lastExpr = ex
                            onAvatarChange("f:${sh.id}:${ex.id}")
                            onColorChange(sw.hex)
                            blinkSeq++
                        }
                        .padding(horizontal = 10.dp, vertical = 5.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    Sym("arrow.triangle.2.circlepath", 11.dp, Theme.Text.primary)
                    T("Randomize", IosFont.caption.copy(fontWeight = FontWeight.Medium), Theme.Text.primary, maxLines = 1)
                }
            }
        }

        if (mode == BotAvatarMode.FACE) {
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                T("Shape", IosFont.caption2.copy(fontWeight = FontWeight.Medium), Sys.secondaryLabel, maxLines = 1)
                BotAvatarShape.entries.chunked(6).forEach { rowShapes ->
                    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        rowShapes.forEach { sh ->
                            val selected = spec.isFace && spec.shape == sh
                            Box(
                                Modifier
                                    .weight(1f)
                                    .height(36.dp)
                                    .clip(RoundedCornerShape(9.dp))
                                    .background(if (selected) Theme.Text.primary.copy(alpha = 0.08f) else Color.Transparent)
                                    .border(
                                        if (selected) 1.25.dp else 0.75.dp,
                                        if (selected) Theme.Text.primary.copy(alpha = 0.6f) else Theme.Palette.border,
                                        RoundedCornerShape(9.dp),
                                    )
                                    .clickable(remember { MutableInteractionSource() }, null) {
                                        Haptics.selection()
                                        lastShape = sh
                                        onAvatarChange("f:${sh.id}:${lastExpr.id}")
                                    },
                                contentAlignment = Alignment.Center,
                            ) {
                                Canvas(Modifier.size(24.dp)) {
                                    drawBotFace(sh, lastExpr, false, activeColor, dark, arcPath)
                                }
                            }
                        }
                    }
                }
            }

            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                T("Expression", IosFont.caption2.copy(fontWeight = FontWeight.Medium), Sys.secondaryLabel, maxLines = 1)
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                    BotAvatarExpr.entries.forEach { ex ->
                        val selected = spec.isFace && spec.expr == ex
                        Box(
                            Modifier
                                .weight(1f)
                                .height(34.dp)
                                .clip(RoundedCornerShape(8.dp))
                                .background(if (selected) Theme.Text.primary.copy(alpha = 0.08f) else Color.Transparent)
                                .border(
                                    if (selected) 1.25.dp else 0.75.dp,
                                    if (selected) Theme.Text.primary.copy(alpha = 0.6f) else Theme.Palette.border,
                                    RoundedCornerShape(8.dp),
                                )
                                .clickable(remember { MutableInteractionSource() }, null) {
                                    Haptics.selection()
                                    lastExpr = ex
                                    onAvatarChange("f:${lastShape.id}:${ex.id}")
                                },
                            contentAlignment = Alignment.Center,
                        ) {
                            Canvas(Modifier.size(22.dp)) {
                                drawBotFace(lastShape, ex, false, activeColor, dark, arcPath)
                            }
                        }
                    }
                }
            }
        } else if (mode == BotAvatarMode.PICTURE) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                Row(
                    Modifier
                        .clip(CircleShape)
                        .background(Theme.Text.primary.copy(alpha = 0.06f))
                        .border(0.75.dp, Theme.Palette.border, CircleShape)
                        .clickable(remember { MutableInteractionSource() }, null, enabled = !saving) { choosePhoto() }
                        .padding(horizontal = 14.dp, vertical = 9.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Sym("photo", 14.dp, Theme.Text.primary)
                    T("Choose Photo", IosFont.subheadline.copy(fontWeight = FontWeight.Medium), Theme.Text.primary, maxLines = 1)
                }
                if (saving) Spinner()
            }
            pictureError?.let { T(it, IosFont.footnote, Theme.Text.destructive) }
        } else {
            Box(
                Modifier
                    .fillMaxWidth()
                    .heightIn(min = 40.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .background(Sys.tertiaryFill)
                    .padding(horizontal = 10.dp, vertical = 8.dp),
                contentAlignment = Alignment.CenterStart,
            ) {
                if (avatar.isEmpty()) {
                    T("Custom emoji (optional)", IosFont.body, Sys.tertiaryLabel, maxLines = 1)
                }
                BasicTextField(
                    value = avatar,
                    onValueChange = {
                        lastEmoji = it
                        onAvatarChange(it)
                    },
                    modifier = Modifier.fillMaxWidth(),
                    singleLine = true,
                    textStyle = IosFont.body.copy(color = Theme.Text.primary),
                    cursorBrush = SolidColor(Theme.accent),
                )
            }
        }

        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            T("Color", IosFont.caption2.copy(fontWeight = FontWeight.Medium), Sys.secondaryLabel, maxLines = 1)
            BOT_AVATAR_PALETTE.chunked(6).forEach { rowColors ->
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    rowColors.forEach { sw ->
                        val selected = activeColor.equals(sw.hex, ignoreCase = true)
                        val body = botFaceBodyColor(sw.hex)
                        val lum = botLuminance(body)
                        val needsRim = (!dark && lum > 0.80f) || (dark && lum < 0.22f)
                        Box(
                            Modifier
                                .weight(1f)
                                .height(30.dp)
                                .clickable(remember { MutableInteractionSource() }, null) {
                                    Haptics.selection()
                                    onColorChange(sw.hex)
                                },
                            contentAlignment = Alignment.Center,
                        ) {
                            Box(
                                Modifier
                                    .size(28.dp)
                                    .then(
                                        if (selected) Modifier.border(1.5.dp, Theme.Text.primary, CircleShape)
                                        else Modifier
                                    ),
                                contentAlignment = Alignment.Center,
                            ) {
                                Box(
                                    Modifier
                                        .size(21.dp)
                                        .clip(CircleShape)
                                        .background(body)
                                        .then(
                                            if (needsRim) Modifier.border(0.75.dp, Theme.Text.primary.copy(alpha = 0.24f), CircleShape)
                                            else Modifier
                                        ),
                                )
                            }
                        }
                    }
                }
            }
        }
    }
}
