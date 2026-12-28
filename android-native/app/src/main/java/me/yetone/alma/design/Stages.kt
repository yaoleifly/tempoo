// A long page of sections put together over the first frames it is up for, a
// section a frame, instead of all in the frame it opens on. A sheet comes up
// from the foot of the screen: its first frame shows the bar and little below
// it, and the sections further down are there before they are in sight
// (postmortem 673).

package me.yetone.alma.design

import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.runtime.withFrameNanos

@Stable
internal class Stages {
    private val here = mutableIntStateOf(1)
    private var asked = 0
    private var all = false

    /** Whether the section that asks is there by now. They come in the order they first ask. */
    @Composable
    fun turn(): Boolean {
        val n = remember { if (all) 0 else ++asked }
        val on by remember { derivedStateOf { here.intValue >= n } }
        return on
    }

    suspend fun bring() {
        while (here.intValue < asked) withFrameNanos { here.intValue++ }
        all = true
    }
}

/** Where the [IosSection]s below come a frame apart; null: all at once. */
internal val LocalStages = staticCompositionLocalOf<Stages?> { null }

/** For a page as tall as the screen whatever is in it: one that fits its content would grow as it opens. */
@Composable
fun Staged(content: @Composable () -> Unit) {
    val stages = remember { Stages() }
    CompositionLocalProvider(LocalStages provides stages, content = content)
    LaunchedEffect(stages) { stages.bring() }
}
