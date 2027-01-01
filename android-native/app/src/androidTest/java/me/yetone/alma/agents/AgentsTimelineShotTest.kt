package me.yetone.alma.agents

import android.content.Intent
import android.graphics.Bitmap
import androidx.compose.animation.core.tween
import androidx.compose.animation.animateContentSize
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import kotlinx.coroutines.runBlocking
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosRow
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Motion
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.design.glassSource
import me.yetone.alma.design.foldingRows
import me.yetone.alma.design.foldingSection
import me.yetone.alma.design.rememberSectionFolds
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.JsonValue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File
import java.time.Instant

/** The Agents list over time: Needs You capped at three, Settled by day
 *  with each row's time, the time × project scrubber open, and the queue
 *  pill, light and dark. */
@RunWith(AndroidJUnit4::class)
class AgentsTimelineShotTest {
    @get:Rule val rule = createComposeRule()

    private val now = Instant.now()
    private fun ago(hours: Double) = now.minusSeconds((hours * 3600).toLong()).toEpochMilli()

    private val spaces = listOf("w1" to "alma", "w2" to "herdr", "w3" to "website")

    /** id, workspace, label, status, hours ago, turn title */
    private val rows = listOf(
        listOf("b1", "w1", "Release notes", "blocked", 0.2, "Tag v0.4.1150"),
        listOf("b2", "w2", "Pane resize", "blocked", 0.5, "Which split wins?"),
        listOf("b3", "w1", "Relay retry", "blocked", 1.0, "Run the migration?"),
        listOf("b4", "w3", "Pricing page", "blocked", 2.0, "Keep the old plan?"),
        listOf("b5", "w1", "Settings search", "blocked", 3.0, "Delete the cache?"),
        listOf("s1", "w1", "Agents by attention", "idle", 0.7, "Sort Needs You first"),
        listOf("s2", "w2", "Socket redial", "idle", 1.5, "Backoff after sleep"),
        listOf("s3", "w1", "Android scrubber", "idle", 2.5, "Heat by count"),
        listOf("s4", "w3", "Docs nav", "idle", 4.0, "Sidebar groups"),
        listOf("s5", "w1", "Thread ledger", "idle", 26.0, "Tombstone on rollback"),
        listOf("s6", "w2", "Copy mode", "idle", 28.0, "Vi keys"),
        listOf("s7", "w1", "iOS widgets", "idle", 30.0, "Lock Screen glance"),
        listOf("s8", "w3", "Blog post", "idle", 52.0, "Native desktop"),
        listOf("s9", "w1", "Voice input", "idle", 75.0, "Hold to talk"),
        listOf("s10", "w2", "Session restore", "idle", 98.0, "Restore on boot"),
        listOf("s11", "w1", "Push on Android", "idle", 122.0, "FCM tokens"),
        listOf("s12", "w1", "Mascot page", "idle", 140.0, "WebKit only"),
        listOf("s13", "w3", "Changelog feed", "idle", 400.0, "RSS"),
        listOf("s14", "w1", "Relay 1.3", "idle", 900.0, "FCM fan-out"),
        listOf("s15", "w2", "Plugin API", "idle", 1500.0, "Hooks"),
        listOf("s16", "w1", "Go server port", "idle", 2200.0, "Mirror origin/main"),
        listOf("s17", "w1", "Themes", "idle", 3000.0, "Base46"),
    )

    private val snapshot = HerdrSnapshot.from(
        JsonValue.of(
            "workspaces" to JsonValue.Arr(spaces.map { (id, label) -> JsonValue.of("workspace_id" to id, "label" to label) }),
            "tabs" to JsonValue.Arr(rows.map { r -> JsonValue.of("tab_id" to r[0], "workspace_id" to r[1], "label" to r[2], "agent_status" to r[3]) }),
            "panes" to JsonValue.Arr(
                rows.map { r ->
                    JsonValue.of(
                        "pane_id" to "p-${r[0]}", "workspace_id" to r[1], "tab_id" to r[0], "agent" to "claude",
                        "agent_status" to r[3], "turn_title" to r[5], "last_active" to ago(r[4] as Double),
                        "blocked_kind" to (if (r[3] == "blocked") "approve" else null), "cwd" to "/Users/me/${r[1]}",
                    )
                },
            ),
        ),
    )

    private val dir: File
        get() = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("timeline-shots")!!

    private fun save(name: String) {
        repeat(2) {
            rule.mainClock.advanceTimeBy(900)
            rule.waitForIdle()
            Thread.sleep(300)
        }
        val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    @Test fun timeline() {
        // The scrubber opens on "Yesterday · alma" by itself, as a dev run does.
        DevFlags.load(Intent().putExtra("ALMA_DEV_HERDR_SCRUB", "1,1"))
        val needs = snapshot.tabs.filter { it.agentStatus == AgentStatus.Blocked }
        val settled = snapshot.tabs.filter { it.agentStatus != AgentStatus.Blocked }
            .sortedByDescending { snapshot.lastActive(it) ?: Instant.MIN }
        val sections = settled.groupBy { AgentTimeSection.of(snapshot.lastActive(it), now) }
        val grid = AgentScrubGrid.of(
            settled.map { AgentScrubGrid.Item(it.id, it.workspaceID, snapshot.lastActive(it)) },
            snapshot.workspaces, now = now,
        )
        var dark by mutableStateOf(false)
        var scrub by mutableStateOf(false)
        var pill by mutableStateOf(false)
        val list = LazyListState()
        rule.mainClock.autoAdvance = false
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark) {
                // The page's blur source, as NavStack gives every page: the
                // scrubber's glass blurs the list under it.
                ProvideGlass {
                    val folds = rememberSectionFolds()
                    Box(Modifier.fillMaxSize().background(Theme.Surface.background)) {
                        LazyColumn(Modifier.fillMaxSize().glassSource().statusBarsPadding(), state = list, contentPadding = PaddingValues(top = 8.dp, bottom = 80.dp)) {
                            item("needs-you") {
                                Column(foldingSection()) {
                                    FoldHeader("Needs You", needs.size, false) {}
                                    Column(Modifier.foldingRows(folds, "needs-you").animateContentSize(tween(250, easing = Motion.enter))) {
                                        needs.take(3).forEach { tab ->
                                            TabListRow(
                                                tab, snapshot, muted = false, read = false, note = RowNote.Approval, pr = null,
                                                open = {}, rename = {}, close = {}, mute = null, pin = null, leading = emptyList(), prItems = emptyList(),
                                            )
                                        }
                                        IosRow(separator = false, contentPadding = PaddingValues(horizontal = 16.dp, vertical = 11.dp)) {
                                            T("${needs.size - 3} more", IosFont.subheadline, Theme.Text.secondary, Modifier.weight(1f), maxLines = 1)
                                        }
                                    }
                                    Spacer(Modifier.height(18.dp))
                                }
                            }
                            for (section in AgentTimeSection.entries) {
                                val tabs = sections[section] ?: continue
                                item("sec-${section.foldKey}") { FoldHeader(section.title, tabs.size, false) {} }
                                tabs.forEachIndexed { i, tab ->
                                    item("row-${tab.id}") {
                                        TabListRow(
                                            tab, snapshot, muted = false, read = false, note = null, pr = null,
                                            open = {}, rename = {}, close = {}, mute = null, pin = null, leading = emptyList(), prItems = emptyList(),
                                            time = AgentTimeSection.rowTime(snapshot.lastActive(tab)!!, now),
                                        )
                                    }
                                }
                                item("sec-${section.foldKey}-end") { Spacer(Modifier.height(18.dp)) }
                            }
                        }
                        if (pill) {
                            Box(Modifier.align(Alignment.TopCenter).statusBarsPadding().padding(top = 6.dp)) { QueuePill(needs.size, 2) {} }
                        }
                        if (scrub) AgentScrubber(grid, Modifier.statusBarsPadding().navigationBarsPadding()) { _, _, _ -> }
                    }
                }
            }
        }
        for (scheme in listOf("light", "dark")) {
            dark = scheme == "dark"
            scrub = false
            pill = false
            rule.mainClock.advanceTimeByFrame()
            rule.runOnUiThread { runBlocking { list.scrollToItem(0) } }
            save("timeline-1-list-$scheme")
            scrub = true
            save("timeline-2-scrubber-$scheme")
            scrub = false
            rule.mainClock.advanceTimeByFrame()
            rule.runOnUiThread { runBlocking { list.scrollToItem(8) } }
            pill = true
            save("timeline-3-pill-$scheme")
        }
    }
}
