package me.yetone.alma.design

import android.view.ViewTreeObserver
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import me.yetone.alma.agents.AgentWorkingIndicator
import me.yetone.alma.agents.AlmaBusy
import me.yetone.alma.agents.SubagentFace
import me.yetone.alma.chat.shimmer
import me.yetone.alma.personal.BotAvatarExpr
import me.yetone.alma.personal.BotAvatarShape
import me.yetone.alma.personal.BotAvatarSpec
import me.yetone.alma.personal.BotLiveFace
import me.yetone.alma.personal.BotMood
import me.yetone.alma.personal.PersonalTypingBubble
import me.yetone.alma.threads.GeneratingDot
import me.yetone.alma.threads.WorkingGrid
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import java.util.concurrent.atomic.AtomicInteger

/** A mark on a page nobody sees draws nothing, and goes on as its page is
 *  back (postmortem 748). In a real window: a Compose rule holds endless
 *  motion still. */
@RunWith(AndroidJUnit4::class)
class MarksOffScreenTest {
    private val draws = AtomicInteger()

    private fun drawn(ms: Long): Int { draws.set(0); Thread.sleep(ms); return draws.get() }

    private val marks: List<Pair<String, @Composable () -> Unit>> = listOf(
        "a chat at work" to { WorkingGrid() },
        "a dot" to { GeneratingDot() },
        "a spinner" to { Spinner() },
        "an agent at work" to { AgentWorkingIndicator() },
        "the orb" to { ThinkingOrb() },
        "typing" to { PersonalTypingBubble() },
        "a shimmer" to { Box(Modifier.size(40.dp).shimmer(true)) },
        "a subagent" to { SubagentFace(24.dp) },
        "Alma at her laptop" to { AlmaBusy() },
        "a bot thinking" to {
            BotLiveFace(BotAvatarSpec(BotAvatarShape.entries.first(), BotAvatarExpr.entries.first()), Color.Gray, 40.dp, BotMood.THINKING)
        },
    )

    @Test fun marksRestWhileTheirPageIsNotShown() {
        val at = mutableStateOf(0)
        val top = mutableStateOf(true)
        val half = mutableStateOf(true)
        val bare = mutableStateOf(true)
        val wrong = ArrayList<String>()
        ActivityScenario.launch(ComponentActivity::class.java).use { s ->
            s.onActivity { a ->
                a.setContent {
                    CompositionLocalProvider(LocalLayerActive provides top.value, LocalHalfShown provides half.value) {
                        Box(Modifier.fillMaxSize(), Alignment.Center) { marks[at.value].second() }
                    }
                    FullScreenCover(!bare.value, {}, inPage = true) {
                        HidesWhatItCovers()
                        Box(Modifier.fillMaxSize().background(Color.Black))
                    }
                }
                a.window.decorView.viewTreeObserver.addOnDrawListener(ViewTreeObserver.OnDrawListener { draws.incrementAndGet() })
            }
            Thread.sleep(1500)
            for ((i, m) in marks.withIndex()) {
                at.value = i
                Thread.sleep(900)
                val up = drawn(800)
                if (up < 4) wrong += "${m.first}: shown, $up frames"
                for ((what, state) in listOf("under another page" to top, "in the other half" to half, "under a picture" to bare)) {
                    state.value = false
                    Thread.sleep(if (state === bare) 700 else 250)
                    val off = drawn(600)
                    if (off > 0) wrong += "${m.first}: $what, $off frames"
                    state.value = true
                    val back = drawn(500)
                    if (back < 3) wrong += "${m.first}: back from $what, $back frames"
                }
            }
        }
        assertEquals("", wrong.joinToString("\n"))
    }

    /** What a cover itself shows goes on, also with another cover pulled aside over it. */
    @Test fun aCoversOwnMarksGoOn() {
        val upper = mutableStateOf(false)
        val solid = mutableStateOf(true)
        ActivityScenario.launch(ComponentActivity::class.java).use { s ->
            s.onActivity { a ->
                a.setContent {
                    Box(Modifier.fillMaxSize())
                    FullScreenCover(true, {}, inPage = true) {
                        HidesWhatItCovers()
                        Box(Modifier.fillMaxSize().background(Color.Black), Alignment.Center) { Spinner() }
                    }
                    FullScreenCover(upper.value, {}, inPage = true) { HidesWhatItCovers { solid.value } }
                }
                a.window.decorView.viewTreeObserver.addOnDrawListener(ViewTreeObserver.OnDrawListener { draws.incrementAndGet() })
            }
            Thread.sleep(2500)
            val own = drawn(800)
            upper.value = true
            Thread.sleep(800)
            val covered = drawn(600)
            solid.value = false
            Thread.sleep(200)
            val pulled = drawn(800)
            assertEquals("own $own, covered $covered, pulled $pulled", listOf(true, true, true), listOf(own >= 4, covered == 0, pulled >= 4))
        }
    }
}
