package me.yetone.alma.chat

import kotlinx.coroutines.runBlocking
import me.yetone.alma.agents.AgentChatGroup
import me.yetone.alma.agents.HerdrChatItem
import me.yetone.alma.agents.HerdrToolCall
import me.yetone.alma.agents.StepsSummary
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Test

class ToolGroupSummariesTest {
    private class StubBackend(
        private val status: Int = 200,
        private val response: JsonValue,
    ) : Backend {
        val paths = mutableListOf<String>()
        override val displayName = "stub"
        override val isEncrypted = true
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            paths.add("$method $path")
            return HttpResponse(status, emptyMap(), response.encoded())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
            throw UnsupportedOperationException()
        override suspend fun socket(path: String): BackendSocket = throw UnsupportedOperationException()
        override suspend fun shutdown() {}
    }

    private fun toolItem(id: String, toolId: String, name: String, summary: String? = null, done: Boolean = true): HerdrChatItem {
        val tool = HerdrToolCall(toolId, name, summary, emptyMap(), null, emptyList(), false, done)
        return HerdrChatItem(id, HerdrChatItem.Kind.Tool, null, emptyList(), tool, queued = false)
    }

    @After
    fun tearDown() {
        ToolGroupSummaryStore.resetForTests()
    }

    @Test
    fun canonicalSegmentKeyMatchesCrossPlatformVectors() {
        assertEquals("alma:2ed1c6d10b2a82e1", ToolGroupSummaries.segmentKey("alma", listOf("call-1", "call-2")))
        assertEquals("herdr:e43acf8b7131a4a5", ToolGroupSummaries.segmentKey("herdr", listOf("agy:1:0", "agy:2:0")))
        assertEquals("", ToolGroupSummaries.segmentKey("herdr", emptyList()))
    }

    @Test
    fun localizedSummaryRespectsChoiceAndSystemLanguage() {
        val entry = ToolGroupSummaryText(
            en = "Checked server logs and fixed crash",
            zh = "排查服务端日志并修复崩溃",
            ja = "サーバーログを確認してクラッシュを修正",
            ru = "Проверил логи сервера и исправил сбой",
        )
        assertEquals("排查服务端日志并修复崩溃", entry.localized(choice = L10n.ZH, systemLang = "en"))
        assertEquals("Checked server logs and fixed crash", entry.localized(choice = L10n.EN, systemLang = "zh"))
        assertEquals("サーバーログを確認してクラッシュを修正", entry.localized(choice = L10n.SYSTEM, systemLang = "ja"))
        assertEquals("Проверил логи сервера и исправил сбой", entry.localized(choice = L10n.SYSTEM, systemLang = "ru"))
        assertEquals("Checked server logs and fixed crash", entry.localized(choice = L10n.SYSTEM, systemLang = "fr"))
        assertEquals("서버 로그 확인 및 충돌 수정", entry.copy(ko = "서버 로그 확인 및 충돌 수정").localized(choice = L10n.KO, systemLang = "en"))
    }

    @Test
    fun fallbackSummaryNormalizesPrefixesAndAvoidsGenericOtherStep() {
        assertEquals(StepsSummary.Kind.Command, StepsSummary.kind("default_api:run_command"))
        assertEquals(StepsSummary.Kind.Read, StepsSummary.kind("mcp_tools_read"))
        assertEquals(StepsSummary.Kind.Edit, StepsSummary.kind("functions.edit_file"))

        val singleWithSummary = toolItem("i1", "t1", "mcp__github__list_issues", summary = "List open PRs").tool!!
        assertEquals("List open PRs", StepsSummary.summary(listOf(singleWithSummary)))

        val singleNoSummary = toolItem("i2", "t2", "mcp__github__list_issues").tool!!
        assertEquals("List issues", StepsSummary.summary(listOf(singleNoSummary)))

        val pair = listOf(
            toolItem("i3", "t3", "mcp__github__list_issues").tool!!,
            toolItem("i4", "t4", "mcp__github__list_issues").tool!!,
        )
        assertEquals("List issues ×2", StepsSummary.summary(pair))
    }

    @Test
    fun storeResolvesHerdrBatchCachesAndHandles404() = runBlocking {
        ToolGroupSummaryStore.resetForTests()
        val items = listOf(
            toolItem("i1", "agy:1:0", "default_api:run_command"),
            toolItem("i2", "agy:2:0", "mcp_tools_read"),
        )
        val key = ToolGroupSummaries.herdrKey(items)
        assertEquals("herdr:e43acf8b7131a4a5", key)

        val groups = AgentChatGroup.grouping(items)
        val backend = StubBackend(
            response = JsonValue.Obj(
                mapOf(
                    "summaries" to JsonValue.Obj(
                        mapOf(
                            key to JsonValue.Obj(
                                mapOf(
                                    "en" to JsonValue.Str("Checked build status and inspected files"),
                                    "zh" to JsonValue.Str("检查构建状态并查看文件"),
                                    "ja" to JsonValue.Str("ビルド状態とファイルを確認"),
                                ),
                            ),
                        ),
                    ),
                    "pending" to JsonValue.Arr(emptyList()),
                ),
            ),
        )

        ToolGroupSummaryStore.resolveHerdr(backend, "pane-1", "sess-1", groups, working = false)
        assertEquals(listOf("POST /api/herdr/step-summaries"), backend.paths)
        assertNotNull(ToolGroupSummaryStore.summary(key))

        // Second call hits memory cache without another HTTP roundtrip.
        ToolGroupSummaryStore.resolveHerdr(backend, "pane-1", "sess-1", groups, working = false)
        assertEquals(1, backend.paths.size)

        // Older server returning 404 disables further requests cleanly.
        ToolGroupSummaryStore.resetForTests()
        val oldBackend = StubBackend(status = 404, response = JsonValue.Obj(mapOf("error" to JsonValue.Str("not found"))))
        ToolGroupSummaryStore.resolveHerdr(oldBackend, "pane-1", "sess-1", groups, working = false)
        ToolGroupSummaryStore.resolveHerdr(oldBackend, "pane-1", "sess-1", groups, working = false)
        assertEquals(1, oldBackend.paths.size)
    }
}
