package me.yetone.alma.chat

import androidx.compose.runtime.mutableStateMapOf
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.agents.AgentChatGroup
import me.yetone.alma.agents.HerdrChatItem
import me.yetone.alma.agents.HerdrToolCall
import me.yetone.alma.networking.Backend
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import java.security.MessageDigest
import java.util.Locale
import me.yetone.alma.support.sharedStateMapOf

/**
 * Localized one-line human summary for a collapsed run of thinking and tool
 * calls, persisted once on the Mac in SQLite (`tool_group_summaries`) and
 * shared across Alma Chat and Herdr Chat.
 */
data class ToolGroupSummaryText(
    val en: String,
    val zh: String,
    val ja: String,
    val ru: String = "",
    val ko: String = "",
) {
    fun localized(
        choice: String = L10n.choice,
        systemLang: String = Locale.getDefault().language,
    ): String {
        val primary = when (choice) {
            L10n.ZH, L10n.ZH_HANT -> "zh"
            L10n.EN -> "en"
            L10n.KO -> "ko"
            else -> systemLang.lowercase(Locale.ROOT)
        }
        when {
            primary.startsWith("zh") && zh.isNotEmpty() -> return zh
            primary.startsWith("ja") && ja.isNotEmpty() -> return ja
            primary.startsWith("ru") && ru.isNotEmpty() -> return ru
            primary.startsWith("ko") && ko.isNotEmpty() -> return ko
            primary.startsWith("en") && en.isNotEmpty() -> return en
        }
        if (en.isNotEmpty()) return en
        if (zh.isNotEmpty()) return zh
        if (ja.isNotEmpty()) return ja
        return ru.ifEmpty { ko }
    }

    companion object {
        fun from(json: JsonValue?): ToolGroupSummaryText? {
            val j = json ?: return null
            val en = j["en"]?.string?.trim().orEmpty()
            val zh = j["zh"]?.string?.trim().orEmpty()
            val ja = j["ja"]?.string?.trim().orEmpty()
            val ru = j["ru"]?.string?.trim().orEmpty()
            val ko = j["ko"]?.string?.trim().orEmpty()
            if (en.isEmpty() && zh.isEmpty() && ja.isEmpty() && ru.isEmpty() && ko.isEmpty()) return null
            return ToolGroupSummaryText(en = en, zh = zh, ja = ja, ru = ru, ko = ko)
        }
    }
}

object ToolGroupSummaries {
    /**
     * Canonical cross-platform cache key: `<scope>:<first 16 hex chars of SHA-256>`.
     * Bit-for-bit identical across Go, TypeScript, Swift, and Kotlin.
     */
    fun segmentKey(scope: String, ids: List<String>): String {
        val clean = ids.map { it.trim() }.filter { it.isNotEmpty() }
        if (clean.isEmpty()) return ""
        val input = scope + ":" + clean.joinToString("|")
        val digest = MessageDigest.getInstance("SHA-256").digest(input.toByteArray(Charsets.UTF_8))
        val hex = buildString(16) {
            for (i in 0 until 8) {
                val v = digest[i].toInt() and 0xff
                append("0123456789abcdef"[v ushr 4])
                append("0123456789abcdef"[v and 0x0f])
            }
        }
        return "$scope:$hex"
    }

    fun almaKey(parts: List<Part>): String {
        val ids = parts.mapNotNull { if (it.kind == PartKind.Tool) it.toolCallId else null }.filter { it.isNotEmpty() }
        return segmentKey("alma", ids)
    }

    fun herdrKey(items: List<HerdrChatItem>): String {
        val ids = items.mapNotNull { item ->
            val t = item.tool
            if (item.kind != HerdrChatItem.Kind.Tool || t == null) null
            else (t.id.ifEmpty { item.id }).takeIf { it.isNotEmpty() }
        }
        return segmentKey("herdr", ids)
    }
}

/**
 * Process-wide in-memory cache and batched resolver for tool-group summaries.
 * Backed by Compose `mutableStateMapOf` so only settled headers whose summary
 * arrives recompose.
 */
object ToolGroupSummaryStore {
    private val cache = sharedStateMapOf<String, ToolGroupSummaryText>()
    private val asked = HashSet<String>()
    private var almaOff = false
    private var herdrOff = false

    fun summary(key: String): String? {
        if (key.isEmpty()) return null
        val entry = cache[key] ?: return null
        val text = entry.localized()
        return text.ifEmpty { null }
    }

    fun apply(key: String, text: ToolGroupSummaryText) {
        if (key.isEmpty()) return
        if (cache[key] != text) {
            cache[key] = text
        }
    }

    fun applyJson(key: String?, json: JsonValue?) {
        if (key.isNullOrEmpty()) return
        val text = ToolGroupSummaryText.from(json) ?: return
        apply(key, text)
    }

    fun resetForTests() {
        cache.clear()
        asked.clear()
        almaOff = false
        herdrOff = false
    }

    suspend fun resolveAlma(
        backend: Backend,
        threadId: String,
        messages: List<ChatMessage>,
        pollScope: CoroutineScope? = null,
    ) {
        if (almaOff) return
        val payload = ArrayList<JsonValue>()
        val reqKeys = ArrayList<String>()
        for (m in messages) {
            if (m.role != MessageRole.Assistant) continue
            for (parts in activitySegmentsOf(m)) {
                val settled = parts.all { p ->
                    if (p.kind == PartKind.Reasoning) p.state != "streaming"
                    else p.state in setOf("output-available", "output-error", "output-denied")
                }
                if (!settled) continue
                val toolIds = parts.mapNotNull { if (it.kind == PartKind.Tool) it.toolCallId else null }.filter { it.isNotEmpty() }
                if (toolIds.isEmpty()) continue
                val key = ToolGroupSummaries.segmentKey("alma", toolIds)
                if (key.isEmpty() || cache.containsKey(key) || !asked.add(key)) continue
                reqKeys.add(key)
                payload.add(
                    JsonValue.Obj(
                        mapOf(
                            "segmentKey" to JsonValue.Str(key),
                            "messageId" to JsonValue.Str(m.id),
                            "toolCallIds" to JsonValue.Arr(toolIds.map { JsonValue.Str(it) }),
                        ),
                    ),
                )
                if (payload.size >= 100) break
            }
            if (payload.size >= 100) break
        }
        if (payload.isEmpty()) return
        runAlmaBatch(backend, threadId, payload, reqKeys, generate = true, pollAttempt = 0, pollScope = pollScope)
    }

    private suspend fun runAlmaBatch(
        backend: Backend,
        threadId: String,
        segments: List<JsonValue>,
        reqKeys: List<String>,
        generate: Boolean,
        pollAttempt: Int,
        pollScope: CoroutineScope?,
    ) {
        val body = JsonValue.Obj(
            mapOf(
                "threadId" to JsonValue.Str(threadId),
                "generate" to JsonValue.Bool(generate),
                "segments" to JsonValue.Arr(segments),
            ),
        )
        val resp = try {
            backend.post("/api/tool-group-summary/batch", body)
        } catch (e: CancellationException) {
            if (generate) asked.removeAll(reqKeys.toSet())
            throw e
        } catch (_: Throwable) {
            if (generate) asked.removeAll(reqKeys.toSet())
            return
        }
        if (resp.status == 404) {
            almaOff = true
            return
        }
        if (!resp.isOK) return
        val obj = resp.json?.obj ?: return
        obj["summaries"]?.obj?.forEach { (k, v) -> applyJson(k, v) }
        val pending = obj["pending"]?.array?.mapNotNull { it.string }?.filter { it.isNotEmpty() }.orEmpty()
        if (pollAttempt < 2 && pending.isNotEmpty() && pollScope != null) {
            val waitMs = if (pollAttempt == 0) 3500L else 6000L
            pollScope.launch {
                delay(waitMs)
                val still = pending.filter { !cache.containsKey(it) }
                if (still.isEmpty()) return@launch
                val nextSegs = still.map { JsonValue.Obj(mapOf("segmentKey" to JsonValue.Str(it))) }
                runAlmaBatch(backend, threadId, nextSegs, emptyList(), generate = false, pollAttempt = pollAttempt + 1, pollScope = pollScope)
            }
        }
    }

    suspend fun resolveHerdr(
        backend: Backend,
        paneId: String,
        sessionId: String?,
        groups: List<AgentChatGroup>,
        working: Boolean,
        pollScope: CoroutineScope? = null,
    ) {
        if (herdrOff) return
        val trailingId = if (working) groups.lastOrNull()?.id else null
        val payload = ArrayList<JsonValue>()
        val reqKeys = ArrayList<String>()
        for (g in groups) {
            if (!g.isSteps || g.id == trailingId) continue
            val tools = g.items.mapNotNull { it.tool }
            if (tools.isEmpty() || !tools.all { it.done }) continue
            val key = ToolGroupSummaries.herdrKey(g.items)
            if (key.isEmpty() || cache.containsKey(key) || !asked.add(key)) continue
            reqKeys.add(key)
            val toolPayload = g.items.take(40).mapNotNull { item ->
                val t = item.tool
                if (item.kind != HerdrChatItem.Kind.Tool || t == null) return@mapNotNull null
                val m = LinkedHashMap<String, JsonValue>()
                m["id"] = JsonValue.Str(t.id.ifEmpty { item.id })
                m["name"] = JsonValue.Str(t.name)
                t.summary?.takeIf { it.isNotEmpty() }?.let { m["summary"] = JsonValue.Str(it.take(120)) }
                herdrToolArg(t)?.takeIf { it.isNotEmpty() }?.let { m["arg"] = JsonValue.Str(it) }
                if (t.isError) m["is_error"] = JsonValue.Bool(true)
                JsonValue.Obj(m)
            }.take(24)
            val thinking = g.items.mapNotNull { item ->
                if (item.kind != HerdrChatItem.Kind.Thinking) null
                else item.text?.trim()?.takeIf { it.isNotEmpty() }?.take(240)?.let { JsonValue.Str(it) }
            }.take(3)
            val gObj = LinkedHashMap<String, JsonValue>()
            gObj["segment_key"] = JsonValue.Str(key)
            gObj["first_item_id"] = JsonValue.Str(g.id)
            gObj["tools"] = JsonValue.Arr(toolPayload)
            if (thinking.isNotEmpty()) gObj["thinking"] = JsonValue.Arr(thinking)
            payload.add(JsonValue.Obj(gObj))
            if (payload.size >= 100) break
        }
        if (payload.isEmpty()) return
        runHerdrBatch(backend, paneId, sessionId, payload, reqKeys, generate = true, pollAttempt = 0, pollScope = pollScope)
    }

    private suspend fun runHerdrBatch(
        backend: Backend,
        paneId: String,
        sessionId: String?,
        groups: List<JsonValue>,
        reqKeys: List<String>,
        generate: Boolean,
        pollAttempt: Int,
        pollScope: CoroutineScope?,
    ) {
        val reqObj = LinkedHashMap<String, JsonValue>()
        reqObj["pane_id"] = JsonValue.Str(paneId)
        reqObj["generate"] = JsonValue.Bool(generate)
        reqObj["groups"] = JsonValue.Arr(groups)
        if (!sessionId.isNullOrEmpty()) reqObj["session_id"] = JsonValue.Str(sessionId)
        val resp = try {
            backend.post("/api/herdr/step-summaries", JsonValue.Obj(reqObj))
        } catch (e: CancellationException) {
            if (generate) asked.removeAll(reqKeys.toSet())
            throw e
        } catch (_: Throwable) {
            if (generate) asked.removeAll(reqKeys.toSet())
            return
        }
        if (resp.status == 404) {
            herdrOff = true
            return
        }
        if (!resp.isOK) return
        val obj = resp.json?.obj ?: return
        obj["summaries"]?.obj?.forEach { (k, v) -> applyJson(k, v) }
        val pending = obj["pending"]?.array?.mapNotNull { it.string }?.filter { it.isNotEmpty() }.orEmpty()
        if (pollAttempt < 2 && pending.isNotEmpty() && pollScope != null) {
            val waitMs = if (pollAttempt == 0) 3500L else 6000L
            pollScope.launch {
                delay(waitMs)
                val still = pending.filter { !cache.containsKey(it) }
                if (still.isEmpty()) return@launch
                val nextGroups = still.map { JsonValue.Obj(mapOf("segment_key" to JsonValue.Str(it))) }
                runHerdrBatch(backend, paneId, sessionId, nextGroups, emptyList(), generate = false, pollAttempt = pollAttempt + 1, pollScope = pollScope)
            }
        }
    }

    private val argKeys = listOf(
        "toolSummary", "description", "command", "CommandLine", "file_path",
        "filePath", "TargetFile", "path", "pattern", "query", "url", "prompt",
    )

    private fun herdrToolArg(t: HerdrToolCall): String? {
        for (k in argKeys) {
            val raw = t.string(k)?.trim()
            if (!raw.isNullOrEmpty()) {
                return raw.split(Regex("\\s+")).joinToString(" ").take(90)
            }
        }
        return null
    }
}
