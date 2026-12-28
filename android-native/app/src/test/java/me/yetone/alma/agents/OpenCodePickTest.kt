package me.yetone.alma.agents

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.DeliveryUnknown
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayError
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.KeyValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

/** OpenCode's model and level, on a new chat and on a running one, where the
 *  computer says it can switch it (`switch`; X: @elespitter). */
class OpenCodePickTest {
    private class Memory : KeyValue {
        val map = HashMap<String, String>()
        override fun get(key: String) = map[key]
        override fun set(key: String, value: String?) { if (value == null) map.remove(key) else map[key] = value }
        override fun contains(key: String) = key in map
    }

    @Before fun setUp() { AgentLaunchPrefs.store = Memory() }

    private fun catalog(text: String) = AgentLaunchCatalog.decode(JsonValue.parse(text))!!
    private fun settings(text: String) = HerdrAgentSettings.from(JsonValue.parse(text))
    private fun pane(agent: String) = HerdrPane.from(JsonValue.parse(
        """{"pane_id":"w1:p1","workspace_id":"w1","tab_id":"w1:t1","agent":"$agent","agent_session":{"agent":"$agent","kind":"id","value":"s1"}}""")!!)!!

    private val models = """"models":[
        {"id":"anthropic/claude-sonnet-5-6","label":"Claude Sonnet 5.6","group":"Anthropic","efforts":["high","max"]},
        {"id":"proxy/claude-sonnet-5-6","label":"Sonnet via proxy","group":"Proxy","efforts":["low","high"]},
        {"id":"groq/openai/gpt-oss-120b","label":"GPT OSS 120B","group":"Groq","efforts":["low","medium","high"]},
        {"id":"zen/plain","label":"Plain","group":"Zen"}
    ],"efforts":[]"""
    private val two = catalog("""{$models,"launch":{"model":["--model","{model}"],"effort":["--variant","{effort}"]},"switch":true,
        "current":{"model":"anthropic/claude-sonnet-5-6","effort":"max"}}""")
    /** OpenCode 1, or an older computer: no `switch`. */
    private val one = catalog("""{"models":[{"id":"zen/plain","label":"plain"}],"efforts":[],"launch":{"model":["--model","{model}"]}}""")

    private class Rig(settings: HerdrAgentSettings?, c: AgentLaunchCatalog?, agent: String = "opencode") {
        val chat = AgentChatModel("p1").also { m -> if (settings != null) m.assume(settings.model, settings.effort, settings.modelProvider) }
        val sent = mutableListOf<String>()
        val refuse = mutableListOf<() -> Unit>()
        val pick = AgentSessionPick({ c }, chat, agent = agent) { command, takeBack -> sent += command; refuse += takeBack }.also { it.devSet(c) }
    }

    @Test fun aNewChatStartsOnThePick() {
        val launch = AgentLaunchChoice(AgentKind.OpenCode) { two }
        launch.devSet(two)
        assertTrue(launch.canPickModel)
        launch.chooseModel("groq/openai/gpt-oss-120b")
        assertEquals(listOf("low", "medium", "high"), launch.efforts)
        assertTrue(launch.canPickEffort)
        launch.chooseEffort("medium")
        assertEquals(listOf("--model", "groq/openai/gpt-oss-120b", "--variant", "medium"), launch.args)
        // Back to no level: the row is there, as nothing says what its own is.
        assertTrue(launch.offersDefaultEffort)
        launch.chooseEffort(null)
        assertEquals(listOf("--model", "groq/openai/gpt-oss-120b"), launch.args)
        assertNull(launch.effortLevel)
        // A model with no variants takes no level.
        launch.chooseModel("zen/plain")
        assertFalse(launch.canPickEffort)
        assertEquals(listOf("--model", "zen/plain"), launch.args)
    }

    @Test fun openCodeOneStartsOnAModelOnly() {
        val launch = AgentLaunchChoice(AgentKind.OpenCode) { one }
        launch.devSet(one)
        launch.chooseModel("zen/plain")
        assertTrue(launch.canPickModel)
        assertFalse(launch.canPickEffort)
        assertEquals(listOf("--model", "zen/plain"), launch.args)
    }

    @Test fun onlyAComputerThatSwitchesHasThePicker() {
        assertTrue(two.switch)
        assertFalse(one.switch)
        for (c in listOf(null, one)) {
            val r = Rig(settings("""{"model":"plain","effort":"high"}"""), c)
            assertFalse(r.pick.available)
            assertFalse(r.pick.canPickModel)
            assertFalse(r.pick.canPickEffort)
            assertFalse(r.chat.switchesModel)
        }
        val r = Rig(settings("""{"model":"claude-sonnet-5-6","modelProvider":"proxy"}"""), two)
        assertTrue(r.pick.canPickModel)
        assertTrue(r.pick.canPickEffort)
        assertTrue(r.chat.switchesModel)
        assertFalse(r.pick.outdated)
    }

    @Test fun theAnswerTellsTheChatItSwitches() = runBlocking {
        val chat = AgentChatModel("p1")
        val pick = AgentSessionPick({ two }, chat, agent = "opencode") { _, _ -> }
        assertFalse(pick.canPickModel)
        pick.load(CoroutineScope(Dispatchers.Unconfined))
        assertTrue(pick.canPickModel)
        assertTrue(chat.switchesModel)
    }

    /** Two providers list one model: the session's own is checked. */
    @Test fun theProviderTellsTwoOfOneModelApart() {
        val s = settings("""{"model":"claude-sonnet-5-6","modelProvider":"proxy","effort":"low"}""")
        assertEquals("proxy", s.modelProvider)
        val m = AgentOpenCodeModels(two, s)
        assertEquals("proxy/claude-sonnet-5-6", m.checkedModel)
        assertEquals("Sonnet via proxy", m.modelLabel)
        assertEquals(listOf("low", "high"), m.efforts)
        assertEquals("low", m.checkedEffort)
        assertEquals("anthropic/claude-sonnet-5-6", AgentOpenCodeModels(two, settings("""{"model":"claude-sonnet-5-6","modelProvider":"anthropic"}""")).checkedModel)
        // A model id with a slash of its own.
        assertEquals("groq/openai/gpt-oss-120b", AgentOpenCodeModels(two, settings("""{"model":"openai/gpt-oss-120b","modelProvider":"groq"}""")).checkedModel)
        // No provider said: found by the name it ends in.
        assertEquals("zen/plain", AgentOpenCodeModels(two, settings("""{"model":"plain"}""")).checkedModel)
    }

    @Test fun theChipNeverShowsTheProvider() {
        val unlisted = AgentOpenCodeModels(two, settings("""{"model":"kimi-k3","modelProvider":"moonshot"}"""))
        assertEquals("kimi-k3", unlisted.modelLabel)
        assertEquals("kimi-k3", unlisted.checkedModel)
        // No default list of levels for a model nobody lists.
        assertEquals(emptyList<String>(), unlisted.efforts)
        // Before the session has a model: what the config starts on.
        assertEquals("Claude Sonnet 5.6", AgentOpenCodeModels(two, settings("{}")).modelLabel)
        val other = two.copy(current = AgentLaunchCurrent("moonshot/kimi-k3"))
        assertEquals("kimi-k3", AgentOpenCodeModels(other, settings("{}")).modelLabel)
    }

    @Test fun aSessionWithNoLevelIsOnDefault() {
        val named = AgentOpenCodeModels(two, settings("""{"model":"claude-sonnet-5-6","modelProvider":"anthropic"}"""))
        // Not the config's "max": that is what a new session starts at.
        assertNull(named.effortLevel)
        assertNull(named.checkedEffort)
        assertEquals("max", AgentOpenCodeModels(two, settings("{}")).effortLevel)
        assertNull(AgentOpenCodeModels(two, settings("""{"model":"claude-sonnet-5-6","modelProvider":"anthropic","effort":"default"}""")).effortLevel)
    }

    @Test fun picksBecomeTheSessionsCommands() {
        val r = Rig(settings("""{"model":"claude-sonnet-5-6","modelProvider":"proxy","effort":"high"}"""), two)
        assertTrue(r.pick.offersDefaultEffort)
        r.pick.chooseModel("anthropic/claude-sonnet-5-6")
        assertEquals("/model anthropic/claude-sonnet-5-6", r.sent.last())
        assertEquals("claude-sonnet-5-6", r.chat.settings.model)
        assertEquals("anthropic", r.chat.settings.modelProvider)
        // It has "high" too, so the level stays.
        assertEquals("high", r.pick.checkedEffort)
        r.pick.chooseEffort("max")
        assertEquals("/effort max", r.sent.last())
        assertEquals("max", r.pick.checkedEffort)
        r.pick.chooseEffort(null)
        assertEquals("/effort default", r.sent.last())
        assertNull(r.pick.effortLevel)
        assertEquals("anthropic/claude-sonnet-5-6", r.pick.checkedModel)
        // "max" is no level of the proxy's: it goes with the model.
        r.pick.chooseEffort("max")
        r.pick.chooseModel("proxy/claude-sonnet-5-6")
        assertNull(r.pick.effortLevel)
        assertEquals("proxy/claude-sonnet-5-6", r.pick.checkedModel)
        // A typed id is the computer's to check: nothing is assumed.
        r.pick.chooseModel("zen/other", custom = true)
        assertEquals("/model zen/other", r.sent.last())
        assertEquals("proxy/claude-sonnet-5-6", r.pick.checkedModel)
    }

    @Test fun aRefusedPickGoesBack() {
        val r = Rig(settings("""{"model":"claude-sonnet-5-6","modelProvider":"proxy","effort":"low"}"""), two)
        // The same bare model of another provider: both parts go back.
        r.pick.chooseModel("anthropic/claude-sonnet-5-6")
        r.refuse.last()()
        assertEquals("proxy/claude-sonnet-5-6", r.pick.checkedModel)
        assertEquals("low", r.pick.checkedEffort)
        r.pick.chooseEffort(null)
        r.refuse.last()()
        assertEquals("low", r.pick.checkedEffort)
    }

    @Test fun theChatStaysForASwitch() {
        val p = pane("opencode")
        for (m in listOf("/model anthropic/claude-sonnet-5-6", "/effort high", "/effort default", " /model zen/plain ")) {
            assertFalse(m, p.commandOpensScreen(m, switchesModel = true))
            assertTrue("$m, no switch", p.commandOpensScreen(m))
        }
        for (m in listOf("/model", "/effort", "/models", "/model a b", "/compact")) assertTrue(m, p.commandOpensScreen(m, switchesModel = true))
        // Another agent's rule isn't touched by it.
        assertTrue(pane("codex").commandOpensScreen("/model", switchesModel = true))
    }

    /** Agents with no slash commands built in still have a live chip. */
    @Test fun theChipIsLiveWithoutBuiltInCommands() {
        assertTrue(AgentCommand.builtIn("grok").none { it.name == "model" })
        val grok = Rig(settings("""{"model":"grok-5"}"""), catalog("""{"models":[{"id":"grok-5"}],"efforts":["low","high"]}"""), agent = "grok")
        assertTrue(grok.pick.canPickModel)
        assertTrue(grok.pick.canPickEffort)
        assertFalse(grok.pick.offersDefaultEffort)
        // Even before the computer answers.
        assertTrue(Rig(null, null, agent = "grok").pick.canPickModel)
    }

    private class Refusing(val message: String) : Backend {
        val prompts = mutableListOf<String>()
        override val displayName = "fake"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            val json = body?.let { JsonValue.parse(it) }
            if (json?.get("method")?.string != "agent.prompt") return HttpResponse(404, emptyMap(), ByteArray(0))
            prompts += json["params"]?.get("text")?.string.orEmpty()
            return HttpResponse(200, emptyMap(), JsonValue.of("error" to JsonValue.of("code" to "opencode_model", "message" to message)).encoded())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> = throw RelayError.NotConnected()
        override suspend fun socket(path: String): BackendSocket = throw RelayError.NotConnected()
        override suspend fun shutdown() {}
    }

    @Test fun theComputersReasonIsShown() = runBlocking {
        val why = "OpenCode's model can't be switched here on mini. Use /models in its terminal"
        val mac = Refusing(why)
        val e = runCatching { AgentsModel(mac, CoroutineScope(Dispatchers.Unconfined)).prompt("p1", "/model zen/plain") }.exceptionOrNull()!!
        assertEquals("asked once, never pasted into the terminal", listOf("/model zen/plain"), mac.prompts)
        // A pick leaves the field alone, so nothing is said to be back in it.
        assertEquals(HerdrSendOutcome.NotSent(why), HerdrSendOutcome.ofPick(e))
        assertEquals(HerdrSendOutcome.NotSent("Not sent; it's back in the field: $why"), HerdrSendOutcome.of(e))
        assertEquals(HerdrSendOutcome.MaybeSent, HerdrSendOutcome.ofPick(DeliveryUnknown("")))
    }
}
