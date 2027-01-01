// Settings with a stand-in computer behind it, for screenshots and taps
// (ALMA_DEV_SCREEN=settings; =toolmodel and =translationmodel open the page a
// background model is picked on). ALMA_DEV_MODELS=agents: only agents, which
// can't run one; =many: a provider with a few hundred models.
// ALMA_DEV_SHEET=window: the sheet as a window of its own, as over another
// window or with a hardware keyboard.
package me.yetone.alma.app

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalWindowInfo
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.JsonValue

@Composable
internal fun DevSettingsSurface(app: AppModel) {
    remember {
        val computer = DevSettingsComputer(DevFlags.env("ALMA_DEV_MODELS").orEmpty())
        app.devUseBackend(computer)
        me.yetone.alma.chat.LiveTranslator.attach(computer)
    }
    // Once the page has the focus, as when a person opens it: before that
    // every sheet is a window of its own (PageLayers).
    var opened by remember { mutableStateOf(DevFlags.env("ALMA_DEV_SHEET") == "window") }
    var closed by remember { mutableStateOf(false) }
    val focused = LocalWindowInfo.current.isWindowFocused
    LaunchedEffect(focused) { if (focused) opened = true }
    if (opened && !closed) me.yetone.alma.settings.SettingsView(app) { closed = true }
}

/** Keeps the settings as the computer does: a PUT is merged in, group by
 *  group, and answered with the whole. */
private class DevSettingsComputer(private val mode: String) : Backend {
    private val settings = mutableMapOf<String, Any?>(
        "favoriteModels" to listOf("magpie:deepseek/deepseek-v4-flash"),
        "liveTranslation" to mapOf("source" to "auto", "target" to "zh-Hans"),
        "whisper" to mapOf("provider" to "mimo"),
    )
    override val displayName = "Mac mini"
    override val isEncrypted = true

    override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
        val answer: Any = when ("$method ${path.substringBefore('?')}") {
            "GET /api/settings" -> settings
            "GET /api/handoff/tool-approvals/grants" -> mapOf(
                "threadIds" to emptyList<String>(), "modes" to emptyMap<String, Any?>(), "asks" to true,
                "defaultMode" to ((settings["security"] as? Map<*, *>)?.get("defaultToolMode")?.let { (it as? JsonValue)?.string ?: it } ?: "ask"),
            )
            "PUT /api/settings" -> {
                // ALMA_DEV_SETTINGS_FAIL: a computer that takes no change.
                if (DevFlags.env("ALMA_DEV_SETTINGS_FAIL") == "1") throw me.yetone.alma.networking.ApiError(500, "The disk is full")
                JsonValue.parse(body!!.decodeToString())!!.obj.orEmpty().forEach { (group, v) ->
                    settings[group] = v.obj?.let { (settings[group] as? Map<*, *>).orEmpty() + it } ?: v
                }
                settings
            }
            "GET /api/models" -> mapOf("data" to models())
            "GET /api/cards/shares" -> mapOf("shares" to listOf(
                sharedPage("q3", "Quarterly metrics", views = 12, passcode = true, expires = "2027-01-15T12:00:00Z", current = "2"),
                sharedPage("trip", "Kyoto trip plan", views = 1),
            ))
            "GET /api/cards/config" -> mapOf("shareServerUrl" to "https://cards.example.com", "defaultShareServerUrl" to "https://share.alma.now", "hasToken" to true)
            "GET /api/translate/live/model" -> mapOf("model" to "openai:gpt-5.5-mini", "from" to "toolModelAuto", "label" to "GPT-5.5 mini")
            else -> return HttpResponse(404, emptyMap(), ByteArray(0))
        }
        return HttpResponse(200, mapOf("content-type" to "application/json"), JsonValue.wrap(answer).encoded())
    }

    private fun sharedPage(slug: String, title: String, views: Int, passcode: Boolean = false, expires: String = "", current: String = "1") = mapOf(
        "sourceKey" to slug, "cardId" to slug, "slug" to slug, "title" to title, "shareUrl" to "https://cards.example.com/s/$slug",
        "visibility" to if (passcode) "passcode" else "unlisted", "viewCount" to views, "expiresAt" to expires,
        "publishedHash" to "1", "currentHash" to current,
    )

    private fun models(): List<Map<String, String>> {
        fun of(provider: String, name: String, type: String, vararg models: Pair<String, String>) =
            models.map { (id, n) -> mapOf("providerId" to provider, "providerName" to name, "providerType" to type, "id" to id, "name" to n) }
        val agents = of("claude", "Claude Code", "acp", "opus" to "Opus 5.6", "sonnet" to "Sonnet 5.6")
        if (mode == "agents") return agents
        val magpie = of(
            "magpie", "Magpie", "custom",
            "deepseek/deepseek-v4-flash" to "DeepSeek V4 Flash · DeepSeek",
            "siliconflow/deepseek-v4-flash" to "DeepSeek V4 Flash · SiliconFlow (Pro, long context)",
            "moonshot/kimi-k2.6" to "Kimi K2.6",
        )
        val many = if (mode == "many") of("router", "OpenRouter", "openrouter", *Array(400) { "lab-${it % 20}/model-$it" to "Model $it" }) else emptyList()
        return agents + of("openai", "OpenAI", "openai", "gpt-5.5" to "GPT-5.5", "gpt-5.5-mini" to "GPT-5.5 mini") + magpie + many
    }

    override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
        throw java.io.IOException("offline")

    override suspend fun socket(path: String): BackendSocket = throw java.io.IOException("offline")
    override suspend fun shutdown() {}
}
