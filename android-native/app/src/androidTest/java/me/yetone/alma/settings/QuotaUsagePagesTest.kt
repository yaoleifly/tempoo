package me.yetone.alma.settings

import android.graphics.Bitmap
import androidx.activity.ComponentActivity
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.captureToImage
import androidx.compose.ui.test.click
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.swipeDown
import androidx.compose.ui.test.swipeUp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import java.io.File
import java.time.Instant
import java.time.LocalDate
import java.util.concurrent.CopyOnWriteArrayList
import me.yetone.alma.app.AlmaApplication
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Theme
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/** Settings › Quota Left and Usage on a screen; pictures in files/lt-shots. */
@RunWith(AndroidJUnit4::class)
class QuotaUsagePagesTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private val app get() = AlmaApplication.app

    private val before = L10n.choice
    @After fun restore() = L10n.set(before)

    private fun at(hours: Int) = Instant.now().plusSeconds(hours * 3600L).toString()
    private fun window(name: String, used: Number, vararg more: Pair<String, Any?>) = mapOf("name" to name, "used" to used) + more

    private val quotas = mapOf(
        "accounts" to listOf(
            mapOf(
                "id" to "c1", "provider" to "claude", "name" to "Claude Code", "account" to "me@example.com", "plan" to "Max",
                "windows" to listOf(window("5 hours", 38, "resetsAt" to at(2)), window("7 days", 71, "resetsAt" to at(80)), window("7 days · Fable", 92, "resetsAt" to at(80))),
            ),
            mapOf(
                "id" to "x1", "provider" to "codex", "name" to "Codex", "label" to "Work", "plan" to "Pro", "balance" to "$12.40",
                "windows" to listOf(window("5 hours", 100, "resetsAt" to at(1)), window("7 days", 55, "resetsAt" to at(100))),
            ),
            mapOf(
                "id" to "a1", "provider" to "agy", "name" to "Antigravity", "account" to "someone.with.a.long.address.for.this.row@example.com", "asOf" to at(-3),
                "windows" to listOf(window("5 hours", 5, "group" to "Gemini", "resetsAt" to at(3)), window("Weekly", 20, "group" to "Claude", "resetsAt" to at(120))),
            ),
            mapOf("id" to "m1", "provider" to "minimax", "name" to "MiniMax", "windows" to listOf(window("Credits", 0, "text" to "12 left"), window("On-demand", 0, "unlimited" to true))),
        ),
    )

    private val usage: Map<String, Any?> = run {
        val today = LocalDate.now()
        val days = (1..today.dayOfMonth).filter { it % 6 != 0 }.map { d ->
            val n = (d * 37) % 23 + 2
            mapOf("date" to today.withDayOfMonth(d).toString(), "totalTokens" to n * 310_000, "cost" to n * 0.21)
        }
        val tokens = days.sumOf { it["totalTokens"] as Int }.toDouble()
        fun share(id: String, from: String, tokens: Int, cost: Double, pricing: String) =
            mapOf("providerId" to from, "providerName" to from, "modelId" to id, "totalTokens" to tokens, "cost" to cost, "pricingStatus" to pricing)
        mapOf(
            "summary" to mapOf(
                "totalCost" to days.sumOf { it["cost"] as Double }, "totalTokens" to tokens, "totalInputTokens" to tokens * 0.2, "totalOutputTokens" to tokens * 0.05,
                "totalCachedTokens" to tokens * 0.7, "totalCacheWriteTokens" to tokens * 0.05, "messageCount" to 1284,
            ),
            "byDate" to days,
            "byProvider" to listOf(share("", "Anthropic", 61_000_000, 42.1, "priced"), share("", "OpenAI", 12_000_000, 9.34, "priced"), share("", "Claude Code (ACP)", 24_000_000, 0.0, "included")),
            "byModel" to listOf(
                share("claude-opus-5-6", "Anthropic", 41_000_000, 35.2, "priced"), share("gpt-6-mini", "OpenAI", 12_000_000, 9.34, "priced"),
                share("claude-sonnet-5-6", "Anthropic", 20_000_000, 6.9, "priced"), share("my-local-model-with-a-long-name-instruct-q4_K_M", "Ollama", 4_000_000, 0.0, "unknown"),
            ) + (1..6).map { share("small-$it", "Ollama", 90_000 - it, 0.0, "unknown") },
        )
    }

    private inner class Computer : Backend {
        val asked = CopyOnWriteArrayList<String>()
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            val a = when {
                path.startsWith("/api/quotas") -> quotas
                path.startsWith("/api/usage/") -> usage
                else -> return HttpResponse(404, emptyMap(), ByteArray(0))
            }
            asked += "$method $path"
            return HttpResponse(200, emptyMap(), JsonValue.wrap(a).encoded())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> = error("no")
        override suspend fun socket(path: String): BackendSocket = error("no")
        override suspend fun shutdown() {}
    }

    private var dark by mutableStateOf(false)
    private var page by mutableStateOf("quota")

    private fun show(first: String): Computer {
        val c = Computer()
        rule.runOnUiThread { L10n.set(L10n.ZH) }
        page = first
        rule.runOnUiThread { app.useBackendForTesting(c) }
        rule.setContent {
            CompositionLocalProvider(LocalApp provides app, LocalDark provides dark) {
                Box(Modifier.fillMaxSize().background(Theme.Surface.grouped)) {
                    key(page) { if (page == "quota") QuotaPage(app) else UsagePage(app) }
                }
            }
        }
        return c
    }

    private fun until(met: () -> Boolean) = rule.waitUntil(10_000, met)
    private fun has(text: String) = rule.onAllNodesWithText(text, substring = true).fetchSemanticsNodes().isNotEmpty()

    @Test fun quotaPage() {
        val c = show("quota")
        until { has("Claude Code") }
        assertTrue(has("62%"))
        shot("quota-light")
        rule.runOnUiThread { L10n.set(L10n.EN); dark = true }
        shot("quota-dark")
        // A pull has the computer ask the vendors now.
        rule.onRoot().performTouchInput { swipeDown(startY = height * 0.3f, endY = height * 0.9f) }
        until { "POST /api/quotas/refresh" in c.asked }
        rule.onRoot().performTouchInput { swipeUp() }
        shot("quota-dark-end")
    }

    @Test fun usagePage() {
        show("usage")
        until { has("Anthropic") || has("claude-opus-5-6") }
        shot("usage-light")
        rule.runOnUiThread { L10n.set(L10n.EN); dark = true }
        // A tap on a day shows its figures, a second one lets it go.
        val before = texts()
        rule.onNodeWithTag("usage.bars").performTouchInput { click() }
        rule.waitForIdle()
        assertTrue("a day is picked", texts() != before)
        shot("usage-dark-picked")
        rule.onNodeWithTag("usage.bars").performTouchInput { click() }
        rule.waitForIdle()
        assertEquals(before, texts())
        rule.onNodeWithTag("usage.tokens").performClick()
        rule.onRoot().performTouchInput { swipeUp() }
        shot("usage-dark-end")
    }

    /** The words on the page, top to bottom. */
    private fun texts(): List<String> =
        rule.onAllNodes(SemanticsMatcher.keyIsDefined(SemanticsProperties.Text), useUnmergedTree = true).fetchSemanticsNodes()
            .flatMap { it.config[SemanticsProperties.Text] }.map { it.text }

    private fun shot(name: String) {
        rule.waitForIdle()
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("lt-shots")!!
        val bmp = rule.onRoot().captureToImage().asAndroidBitmap()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }
}
