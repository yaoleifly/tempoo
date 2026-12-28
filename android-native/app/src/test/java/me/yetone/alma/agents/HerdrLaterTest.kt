package me.yetone.alma.agents

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant

class HerdrLaterTest {
    private class FakeLaterBackend : Backend {
        override val displayName = "Test Mac"
        override val isEncrypted = false
        val later = LinkedHashMap<String, Long>()
        var failPut = false
        var lastPut: JsonValue? = null
        /** null: a host too old to keep them. */
        var done: LinkedHashMap<String, Long>? = null
        /** A tab whose agent works: the host won't mark it. */
        var busy: String? = null

        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            if (path.startsWith("/api/herdr/done")) {
                val marks = done ?: return HttpResponse(404, emptyMap(), ByteArray(0))
                if (method == "PUT") {
                    val parsed = body?.let { JsonValue.parse(it) }
                    lastPut = parsed
                    val tab = parsed?.get("tab")?.string.orEmpty()
                    if (tab == busy) {
                        val refusal = JsonValue.of("error" to JsonValue.of("code" to "busy", "message" to "This chat isn't finished yet."))
                        return HttpResponse(409, emptyMap(), refusal.encoded())
                    }
                    val at = parsed?.get("done")?.long
                    when {
                        at != null -> marks[tab] = at
                        parsed?.get("done")?.bool == true -> marks[tab] = 1_800_000_000_000L
                        else -> marks.remove(tab)
                    }
                    if (tab in marks) later.remove(tab)
                }
                return HttpResponse(200, mapOf("content-type" to "application/json"), JsonValue.of("tabs" to marks).encoded())
            }
            if (path.startsWith("/api/herdr/later")) {
                if (method == "PUT") {
                    val parsed = body?.let { JsonValue.parse(it) }
                    lastPut = parsed
                    if (failPut) return HttpResponse(500, emptyMap(), ByteArray(0))
                    val tabsObj = parsed?.get("tabs")?.obj
                    if (tabsObj != null) {
                        later.clear()
                        for ((k, v) in tabsObj) {
                            v.long?.takeIf { it > 0 }?.let { later[k] = it }
                        }
                    } else {
                        val tab = parsed?.get("tab")?.string
                        val until = parsed?.get("until")?.long
                        if (tab != null) {
                            if (until != null && until > 0) { later[tab] = until; done?.remove(tab) } else later.remove(tab)
                        }
                    }
                }
                return HttpResponse(200, mapOf("content-type" to "application/json"), JsonValue.of("tabs" to later).encoded())
            }
            return HttpResponse(404, emptyMap(), ByteArray(0))
        }

        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> {
            throw UnsupportedOperationException()
        }

        override suspend fun socket(path: String): BackendSocket {
            throw UnsupportedOperationException()
        }

        override suspend fun shutdown() {}
    }

    private fun snap(vararg tabIds: String): HerdrSnapshot {
        val tabs = tabIds.map { JsonValue.of("tab_id" to it, "workspace_id" to "w1", "label" to it, "agent_status" to "done") }
        val panes = tabIds.map { JsonValue.of("pane_id" to "p$it", "workspace_id" to "w1", "tab_id" to it, "agent" to "claude", "agent_status" to "done") }
        return HerdrSnapshot.from(JsonValue.of(
            "workspaces" to listOf(JsonValue.of("workspace_id" to "w1", "label" to "alma")),
            "tabs" to tabs, "panes" to panes,
        ))
    }

    @Test fun syncApplySetCancelAndRollback() {
        val backend = FakeLaterBackend()
        val model = AgentsModel(backend, CoroutineScope(Dispatchers.Unconfined))
        assertNull(model.later)

        val t1 = Instant.ofEpochMilli(1_900_000_000_000L)
        assertTrue(model.apply(JsonValue.of("type" to "later", "tabs" to mapOf("tab-1" to t1.toEpochMilli()))))
        assertEquals(t1, model.later?.get("tab-1"))

        val t2 = Instant.ofEpochMilli(1_900_003_600_000L)
        model.setLater("tab-2", t2)
        assertEquals(t2, model.later?.get("tab-2"))
        assertEquals(t2.toEpochMilli(), backend.later["tab-2"])

        model.setLater("tab-1", null)
        assertNull(model.later?.get("tab-1"))
        assertFalse(backend.later.containsKey("tab-1"))

        backend.failPut = true
        model.setLater("tab-fail", t2)
        assertNull(model.later?.get("tab-fail"))
        assertEquals(t2, model.later?.get("tab-2"))
    }

    @Test fun doneIsKeptByTheHostAndExcludesLater() = runBlocking {
        val backend = FakeLaterBackend().apply { done = LinkedHashMap() }
        val model = AgentsModel(backend, CoroutineScope(Dispatchers.Unconfined))
        assertNull("nothing is offered before the host has answered", model.doneTabs)

        val marked = Instant.ofEpochMilli(1_790_000_000_000L)
        assertTrue(model.apply(JsonValue.of("type" to "done", "tabs" to mapOf("tab-1" to marked.toEpochMilli()))))
        assertEquals(mapOf("tab-1" to marked), model.doneTabs)

        assertTrue(model.apply(JsonValue.of("type" to "later", "tabs" to emptyMap<String, Long>())))
        // A chat put off is put off no longer once it is Done.
        val until = Instant.ofEpochMilli(1_900_000_000_000L)
        model.setLater("tab-2", until)
        model.setDone("tab-2", true)
        assertEquals(JsonValue.of("tab" to "tab-2", "done" to true), backend.lastPut)
        assertEquals("the host's own time", Instant.ofEpochMilli(1_800_000_000_000L), model.doneTabs?.get("tab-2"))
        assertNull(model.later?.get("tab-2"))

        // And the other way round.
        model.setLater("tab-2", until)
        assertNull(model.doneTabs?.get("tab-2"))
        assertEquals(until, model.later?.get("tab-2"))

        // Undo of that gives the mark back as it was.
        model.setDone("tab-2", true, marked)
        assertEquals(marked.toEpochMilli(), backend.lastPut?.get("done")?.long)
        assertEquals(marked, model.doneTabs?.get("tab-2"))

        model.setDone("tab-2", false)
        assertEquals(JsonValue.of("tab" to "tab-2", "done" to false), backend.lastPut)
        assertNull(model.doneTabs?.get("tab-2"))
    }

    @Test fun aChatStillAtWorkIsNotMarkedDone() = runBlocking {
        val backend = FakeLaterBackend().apply { done = LinkedHashMap(); busy = "tab-1" }
        val model = AgentsModel(backend, CoroutineScope(Dispatchers.Unconfined))
        val until = Instant.ofEpochMilli(1_900_000_000_000L)
        assertTrue(model.apply(JsonValue.of("type" to "later", "tabs" to emptyMap<String, Long>())))
        model.setLater("tab-1", until)
        val e = runCatching { model.setDone("tab-1", true) }.exceptionOrNull()
        assertEquals("This chat isn't finished yet", e?.message)
        assertEquals(emptyMap<String, Instant>(), model.doneTabs)
        assertEquals("still put off", mapOf("tab-1" to until), model.later)
    }

    @Test fun aHostWithoutDoneOffersNone() = runBlocking {
        val model = AgentsModel(FakeLaterBackend(), CoroutineScope(Dispatchers.Unconfined))
        assertTrue(runCatching { model.setDone("tab-1", true) }.isFailure)
        assertNull(model.doneTabs)
    }

    @Test fun fleetScopesDoneAcrossComputers() = runBlocking {
        val b1 = FakeLaterBackend().apply { done = LinkedHashMap() }
        val m1 = AgentsModel(b1, CoroutineScope(Dispatchers.Unconfined)).apply { devShow(snap("t1"), live = true) }
        // The second computer runs an older Alma.
        val m2 = AgentsModel(FakeLaterBackend(), CoroutineScope(Dispatchers.Unconfined)).apply { devShow(snap("t1"), live = true) }
        assertTrue(m1.apply(JsonValue.of("type" to "done", "tabs" to emptyMap<String, Long>())))
        val fleet = AgentFleet(listOf(
            AgentFleet.Member("mac", "Mac", m1, null),
            AgentFleet.Member("studio", "Studio", m2, "studio"),
        ))
        val other = HerdrScope.scoped("t1", "studio")
        assertTrue(fleet.keepsDone("t1"))
        assertFalse(fleet.keepsDone(other))
        // Both finished and weren't opened: news of each, until one is Done.
        assertEquals(setOf("t1", other), fleet.doneUnread.map { it.tabID }.toSet())
        fleet.setDone(fleet.snapshot.tab("t1")!!, true)
        assertEquals(setOf("t1"), fleet.doneTabs?.keys)
        assertEquals(listOf(other), fleet.doneUnread.map { it.tabID })
    }

    @Test fun fleetScopesLaterAcrossComputers() {
        val b1 = FakeLaterBackend()
        val b2 = FakeLaterBackend()
        val m1 = AgentsModel(b1, CoroutineScope(Dispatchers.Unconfined)).apply { devShow(snap("t1"), live = true) }
        val m2 = AgentsModel(b2, CoroutineScope(Dispatchers.Unconfined)).apply { devShow(snap("t1"), live = true) }
        val t1 = Instant.ofEpochMilli(1_900_000_000_000L)
        val t2 = Instant.ofEpochMilli(1_900_007_200_000L)
        assertTrue(m1.apply(JsonValue.of("type" to "later", "tabs" to mapOf("t1" to t1.toEpochMilli()))))
        assertTrue(m2.apply(JsonValue.of("type" to "later", "tabs" to mapOf("t1" to t2.toEpochMilli()))))

        val fleet = AgentFleet(listOf(
            AgentFleet.Member("mac", "Mac", m1, null),
            AgentFleet.Member("studio", "Studio", m2, "studio"),
        ))
        val scopedT1 = HerdrScope.scoped("t1", "studio")
        assertTrue(fleet.keepsLater("t1"))
        assertTrue(fleet.keepsLater(scopedT1))
        assertEquals(t1, fleet.later?.get("t1"))
        assertEquals(t2, fleet.later?.get(scopedT1))

        val studioTab = fleet.snapshot.tab(scopedT1)!!
        fleet.setLater(studioTab, null)
        assertEquals(t1, m1.later?.get("t1"))
        assertNull(m2.later?.get("t1"))
    }
}
