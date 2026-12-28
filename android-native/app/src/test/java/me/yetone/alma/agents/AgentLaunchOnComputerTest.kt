package me.yetone.alma.agents

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayError
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import java.io.IOException

/** A new chat's first message is made by the computer (POST
 *  /api/herdr/launch): a phone that loses its link, or goes to its Home
 *  Screen, while the agent starts asks again under the same id and picks up
 *  the outcome; it never runs the steps a second time. Mirrors iOS's
 *  HerdrLaunchTests. */
class AgentLaunchOnComputerTest {
    private class Mac : Backend {
        /** What each POST answers, in turn: null for a dropped link. */
        val answers = ArrayDeque<Pair<Int, JsonValue>?>()
        val bodies = mutableListOf<JsonValue>()
        var rpcs = 0
        var onLaunch: ((String) -> Unit)? = null
        override val displayName = "fake"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            if (path == "/api/herdr/rpc") {
                rpcs++
                return HttpResponse(200, emptyMap(), JsonValue.of("result" to JsonValue.of()).encoded())
            }
            if (path != "/api/herdr/launch") return HttpResponse(404, emptyMap(), ByteArray(0))
            val json = body?.let { JsonValue.parse(it) } ?: JsonValue.Null
            bodies += json
            json["id"]?.string?.let { onLaunch?.invoke(it) }
            val next = answers.removeFirstOrNull() ?: throw IOException("link lost")
            return HttpResponse(next.first, emptyMap(), next.second.encoded())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
            throw RelayError.NotConnected()
        override suspend fun socket(path: String): BackendSocket = throw RelayError.NotConnected()
        override suspend fun shutdown() {}
    }

    private val snap = HerdrSnapshot.from(
        JsonValue.parse(
            """{"workspaces":[{"workspace_id":"w1","label":"app","tab_count":1}],
            "tabs":[{"tab_id":"t9","workspace_id":"w1","label":"9"}],
            "panes":[{"pane_id":"p9","workspace_id":"w1","tab_id":"t9"}]}""",
        )!!,
    )

    @Before fun setUp() {
        AgentsModel.launchRetryMs = 5L
    }

    @After fun tearDown() {
        AgentsModel.launchRetryMs = 1_000L
        AgentsModel.launchRelinkMs = 300_000L
    }

    /** The login picked goes along with the launch; none does on the default one. */
    @Test fun theAccountGoesAlong() = runBlocking {
        val mac = Mac()
        val m = AgentsModel(mac, CoroutineScope(Dispatchers.Unconfined)).apply { devShow(snap, live = false) }
        val done = 200 to JsonValue.of("state" to "done", "pane_id" to "p9")
        mac.answers.addAll(listOf(done, done))
        val ws = m.snapshot.workspace("w1")!!
        m.newAgentTabAndPrompt(ws, null, AgentKind.Codex, worktree = false, prompt = "Hi", account = "acc1")
        m.newAgentTabAndPrompt(ws, null, AgentKind.Codex, worktree = false, prompt = "Hi")
        assertEquals(listOf("acc1", null), mac.bodies.map { it["account"]?.string })
    }

    @Test fun aLostLinkAsksAgainUnderTheSameIdUntilTheComputerIsDone() = runBlocking {
        val mac = Mac()
        val m = AgentsModel(mac, CoroutineScope(Dispatchers.Unconfined)).apply { devShow(snap, live = false) }
        mac.answers.addAll(
            listOf(
                null,
                502 to JsonValue.of(),
                200 to JsonValue.of("state" to "running"),
                null,
                200 to JsonValue.of("state" to "done", "pane_id" to "p9"),
            ),
        )
        mac.onLaunch = { id ->
            if (mac.bodies.size == 1) m.apply(JsonValue.of("type" to "worktree_progress", "id" to id, "step" to "agent", "detail" to "Claude"))
        }
        val heard = mutableListOf<WorktreeStep>()
        val out = m.newAgentTabAndPrompt(snap.workspace("w1")!!, "~/app", AgentKind.Claude, worktree = false, prompt = "Fix the build", args = listOf("--model", "opus")) { heard += it }
        assertEquals(CreatedTab("p9", null), out)
        assertEquals(listOf(WorktreeStep("agent", "Claude")), heard)
        assertEquals(5, mac.bodies.size)
        assertEquals(1, mac.bodies.mapNotNull { it["id"]?.string }.toSet().size)
        val first = mac.bodies.first()
        assertEquals("w1", first["workspace_id"]?.string)
        assertEquals("~/app", first["cwd"]?.string)
        assertEquals("claude", first["agent"]?.string)
        assertEquals(false, first["worktree"]?.bool)
        assertEquals(listOf("--model", "opus"), first["args"]?.array?.mapNotNull { it.string })
        assertEquals("Fix the build", first["prompt"]?.string)
        assertEquals("the phone runs no step itself", 0, mac.rpcs)
    }

    @Test fun aFailedTabThrowsAndAnOlderComputerFallsBackToThePhoneSteps() = runBlocking {
        val mac = Mac()
        val m = AgentsModel(mac, CoroutineScope(Dispatchers.Unconfined)).apply { devShow(snap, live = false) }
        val ws = snap.workspace("w1")!!
        mac.answers.add(200 to JsonValue.of("state" to "failed", "error" to JsonValue.of("code" to "worktree_failed", "message" to "branch exists")))
        val err = runCatching { m.newAgentTabAndPrompt(ws, null, AgentKind.Claude, worktree = true, prompt = "Hi") }.exceptionOrNull()
        assertTrue(err is AgentError && err.message == "branch exists" && err.code == "worktree_failed")
        assertEquals(0, mac.rpcs)

        val blocked = Mac().also {
            it.answers.add(200 to JsonValue.of("state" to "done", "pane_id" to "p9", "prompt_error" to "trust this folder?", "typed" to false))
        }
        val mb = AgentsModel(blocked, CoroutineScope(Dispatchers.Unconfined)).apply { devShow(snap, live = false) }
        assertEquals(CreatedTab("p9", "trust this folder?"), mb.newAgentTabAndPrompt(ws, null, AgentKind.Claude, worktree = true, prompt = "Hello"))
        assertEquals("trust this folder?", mb.startFailures["p9"])

        // No such route (an older Alma): the phone makes the tab itself.
        mac.answers.add(404 to JsonValue.of("error" to "Route not found"))
        runCatching { m.newAgentTabAndPrompt(ws, null, null, worktree = false, prompt = "") }
        assertTrue(mac.rpcs > 0)
    }

    @Test fun aLinkThatStaysDownGivesUp() = runBlocking {
        AgentsModel.launchRelinkMs = 30L
        val mac = Mac()
        val m = AgentsModel(mac, CoroutineScope(Dispatchers.Unconfined)).apply { devShow(snap, live = false) }
        val err = runCatching { m.newAgentTabAndPrompt(snap.workspace("w1")!!, null, AgentKind.Claude, worktree = false, prompt = "Hi") }.exceptionOrNull()
        assertTrue(err is IOException)
        assertTrue(mac.bodies.size > 1)
    }
}
