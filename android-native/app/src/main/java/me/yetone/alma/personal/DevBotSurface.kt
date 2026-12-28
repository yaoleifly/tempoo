// Screenshots of a bot's page with its routines and memory, no computer
// needed: ALMA_DEV_SCREEN=botdetail opens Writer's page in Bots & Rooms;
// ALMA_DEV_BOT picks another bot ("alma"; "dev", which runs on Claude Code;
// "list", the bots themselves), ALMA_DEV_BOT_PAGE pushes one of
// its pages on top ("routine:r2", "routine:new", "memory", "note:2026-12-19").

package me.yetone.alma.personal

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import me.yetone.alma.app.AppModel
import me.yetone.alma.design.Theme
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayError
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.JsonValue
import java.time.Instant
import java.time.LocalDate

@Composable
internal fun DevBotSurface(app: AppModel) {
    val path = remember {
        val models = listOfNotNull(
            JsonValue.parse("""{"providerId":"anthropic","providerName":"Anthropic","id":"claude-opus-5-5","name":"Claude Opus 5.5","capabilities":{"reasoning":true,"vision":true,"reasoningLevels":["low","medium","high","xhigh","max"]}}"""),
            JsonValue.parse("""{"providerId":"openai","providerName":"OpenAI","id":"gpt-5.5","name":"GPT-5.5","capabilities":{"reasoning":true,"vision":true}}"""),
            JsonValue.parse("""{"providerId":"cc","providerType":"acp","providerName":"Claude Code (ACP)","id":"opus","name":"Opus 5.6"}"""),
        ).mapNotNull { me.yetone.alma.chat.ModelInfo.from(it) }
        app.devSeedModels(models, models.first().id, "high")
        app.devUseBackend(DevBotBackend(more = listOf(mapOf("id" to "dev", "slug" to "dev", "name" to "Developer", "description" to "Fixes what breaks.", "model" to "cc:opus", "enabled" to true))))
        val bot = DevFlags.env("ALMA_DEV_BOT") ?: "writer"
        val page = DevFlags.env("ALMA_DEV_BOT_PAGE")
        if (bot == "list") emptyList() else listOfNotNull(
            "bot:$bot",
            when {
                page == null -> null
                page.startsWith("routine:") -> BotLifePage.routine(bot, page.removePrefix("routine:"))
                page == "memory" -> BotLifePage.memory(bot)
                page.startsWith("note:") -> BotLifePage.note(bot, page.removePrefix("note:"))
                else -> null
            },
        )
    }
    Box(Modifier.fillMaxSize().background(Theme.Surface.grouped).statusBarsPadding()) {
        BotsDirectoryPage(app, initialPath = path) {}
    }
}

/** A computer that knows two bots, their routines and their memory. */
internal class DevBotBackend(private val rooms: List<Any> = emptyList(), private val more: List<Any> = emptyList()) : Backend {
    override val displayName = "Studio"
    override val isEncrypted = false

    private val today = LocalDate.now()
    private fun day(n: Long) = today.minusDays(n).toString()

    private val channel = mapOf("platform" to "feishu", "chatId" to "oc_design", "name" to "Design review", "botId" to "writer")
    private fun bot(id: String) = more.firstNotNullOfOrNull { b -> (b as? Map<*, *>)?.takeIf { it["id"] == id }?.entries?.associate { "${it.key}" to it.value } } ?: when (id) {
        "alma" -> mapOf(
            "id" to "alma", "slug" to "alma", "name" to "Alma", "description" to "Your everyday assistant.",
            "isDefault" to true, "enabled" to true, "dmThreadId" to "t-alma",
        )
        else -> mapOf(
            "id" to "writer", "slug" to "writer", "name" to "Writer", "avatar" to "✍️",
            "description" to "Drafts release notes and the weekly update.", "model" to "anthropic:claude-opus-5-5",
            "isDefault" to false, "enabled" to true, "dmThreadId" to "t-writer", "channels" to listOf(channel),
            "proactive" to true,
        )
    }

    private fun job(id: String, name: String, type: String, schedule: String, enabled: Boolean, prompt: String, deliverTo: String? = null, botId: String = "writer", checkIn: Boolean = false) = mapOf(
        "id" to id, "name" to name, "scheduleType" to type, "schedule" to schedule, "enabled" to enabled,
        "executionMode" to if (deliverTo != null) "isolated" else "main",
        "lastRunAt" to Instant.now().minusSeconds(3600 * 5).toString(), "runCount" to 12,
        "payload" to buildMap {
            put("botId", botId); put("agentTurn", prompt)
            if (checkIn) put("botCheckIn", true)
            if (type == "cron") put("timezone", "Asia/Shanghai")
            if (deliverTo != null) { put("deliverTo", deliverTo); put("deliveryPlatform", "feishu") }
        },
    )

    private fun routines(botId: String) = if (botId == "alma") listOf(
        job("a1", "Morning brief", "cron", "30 8 * * *", true, "Summarize my inbox and calendar for today.", botId = "alma"),
    ) else listOf(
        job("ci", "Check in", "cron", "30 9,13,17,21 * * *", true, "Look around and text me only if something is worth saying.", checkIn = true),
        job("r1", "Morning brief", "cron", "30 8 * * *", true, "Read what shipped yesterday and draft three lines for the changelog."),
        job("r2", "Design review digest", "cron", "0 17 * * 1-5", true, "Post a short digest of today's design decisions.", deliverTo = "oc_design"),
        job("r3", "Inbox sweep", "every", "2h", false, "Look for release questions in my inbox and draft replies."),
    )

    private val memory = """
        # Memory

        - Release notes go out on Fridays, in English and Chinese.
        - Keep changelog lines under 80 characters; no emoji.
        - The design review chat wants decisions, not discussion.
    """.trimIndent()

    private fun memoryJson(botId: String, content: String = memory) = mapOf(
        "dir" to "~/.config/alma/bots/$botId",
        "memoryPath" to "~/.config/alma/bots/$botId/MEMORY.md",
        "memory" to content,
        "notes" to (0L until 8L).map { mapOf("date" to day(it), "path" to "memory/${day(it)}.md", "size" to 640 + it * 233) },
        "people" to listOf(mapOf("name" to "Ada", "path" to "people/ada.md"), mapOf("name" to "Bo", "path" to "people/bo.md"), mapOf("name" to "Lin", "path" to "people/lin.md")),
    )

    private fun ok(v: Any?) = HttpResponse(200, mapOf("content-type" to "application/json"), JsonValue.wrap(v).encoded())
    private fun missing() = HttpResponse(404, mapOf("content-type" to "application/json"), JsonValue.of("error" to "not found").encoded())

    override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
        val p = path.substringBefore('?')
        val sent = body?.let { JsonValue.parse(it.toString(Charsets.UTF_8)) }
        return when {
            p == "/api/bots" -> ok(mapOf("bots" to listOf(bot("alma"), bot("writer")) + more, "proposals" to emptyList<Any>(), "templates" to emptyList<Any>()))
            p == "/api/rooms" -> ok(mapOf("rooms" to rooms))
            p == "/api/groups/targets" -> ok(mapOf("targets" to emptyList<Any>(), "memberships" to emptyList<Any>()))
            p.startsWith("/api/bots/") -> {
                val rest = p.removePrefix("/api/bots/").split('/')
                val id = rest[0]
                when (rest.getOrNull(1)) {
                    null -> if (method == "PUT") ok(bot(id) + (sent?.get("proactive")?.bool?.let { mapOf("proactive" to it) } ?: emptyMap()))
                    else ok(mapOf("bot" to bot(id), "soul" to "You are ${if (id == "alma") "Alma" else "Writer"}. Plain words, short sentences.", "groups" to emptyList<Any>()) + (if (id == "alma") emptyMap() else mapOf("user" to "Ada, who leads the design team. Prefers short answers.")))
                    "routines" -> ok(mapOf("routines" to routines(id)))
                    "memory" -> when (rest.getOrNull(2)) {
                        null -> ok(memoryJson(id, sent?.get("content")?.string ?: memory))
                        "notes" -> ok(mapOf("date" to rest[3], "content" to note(rest[3])))
                        "search" -> ok(mapOf("results" to listOf(
                            mapOf("source" to "file", "path" to "memory/${day(1)}.md", "line" to 4, "text" to "Ada asked for the changelog to lead with the fix, not the feature."),
                            mapOf("source" to "file", "path" to "MEMORY.md", "line" to 3, "text" to "Release notes go out on Fridays, in English and Chinese."),
                            mapOf("source" to "memory", "id" to "m1", "content" to "Ada prefers short PRs.", "score" to 0.81),
                        )))
                        else -> missing()
                    }
                    else -> missing()
                }
            }
            p.startsWith("/api/cron/jobs") -> ok(mapOf("ok" to true))
            else -> missing()
        }
    }

    private fun note(date: String) = """
        ## $date

        - Drafted the Friday release notes; Ada asked for the changelog to lead with the fix, not the feature.
        - Design review settled on hairline separators for the settings pages.
        - Bo is out next week; Lin covers the Android build.
    """.trimIndent()

    override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
        throw RelayError.NotConnected()
    override suspend fun socket(path: String): BackendSocket = throw RelayError.NotConnected()
    override suspend fun shutdown() {}
}
