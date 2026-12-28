package me.yetone.alma.support

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.ImageDecoder
import android.graphics.drawable.AnimatedImageDrawable
import android.widget.ImageView
import androidx.compose.foundation.Image
import androidx.compose.runtime.Composable
import androidx.compose.runtime.key
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.viewinterop.AndroidView
import java.nio.ByteBuffer
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import me.yetone.alma.design.LocalReduceMotion

/** The most pixels a frame has that is unpacked over and over (16 MB). */
private const val PLAY_PIXELS = 4 shl 20

/** Whether [data] is of a kind that can move: a GIF, or a WebP that says it does. */
internal fun canMove(data: ByteArray): Boolean {
    fun at(i: Int, word: String) = data.size >= i + word.length && word.indices.all { data[i + it] == word[it].code.toByte() }
    return at(0, "GIF8") || (at(0, "RIFF") && at(8, "WEBPVP8X") && data.size > 20 && data[20].toInt() and 2 != 0)
}

/** The picture in [data] as one that plays over and over; null when it doesn't move. */
internal suspend fun movingPicture(data: ByteArray): AnimatedImageDrawable? {
    if (!canMove(data)) return null
    return withContext(Dispatchers.Default) {
        runCatching {
            val size = BitmapFactory.Options().apply { inJustDecodeBounds = true }
            BitmapFactory.decodeByteArray(data, 0, data.size, size)
            if (size.outWidth.toLong() * size.outHeight > PLAY_PIXELS) return@runCatching null
            val drawable = ImageDecoder.decodeDrawable(ImageDecoder.createSource(ByteBuffer.wrap(data)))
            (drawable as? AnimatedImageDrawable)?.apply { repeatCount = AnimatedImageDrawable.REPEAT_INFINITE }
        }.getOrNull()
    }
}

/** [image], or [moving] in its place, playing while it is on screen; not where the phone is told to keep still. */
@Composable
internal fun PlayingImage(image: Bitmap, moving: AnimatedImageDrawable?, name: String?, modifier: Modifier = Modifier) {
    if (moving == null || LocalReduceMotion.current) {
        Image(remember(image) { image.asImageBitmap() }, contentDescription = name, contentScale = ContentScale.Fit, modifier = modifier)
        return
    }
    key(moving) {
        AndroidView(
            factory = { c ->
                ImageView(c).apply {
                    scaleType = ImageView.ScaleType.FIT_CENTER
                    setImageDrawable(moving)
                    moving.start()
                }
            },
            modifier = modifier.semantics {
                if (name != null) { contentDescription = name; role = Role.Image }
            },
            onRelease = {
                moving.stop()
                it.setImageDrawable(null)
            },
        )
    }
}
