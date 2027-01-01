package me.yetone.alma.agents

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import me.yetone.alma.chat.ModelInfo
import me.yetone.alma.chat.effortLabel
import me.yetone.alma.chat.modelLevels
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayError
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.KeyValue
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

/** The model and thinking level a new agent chat starts on: what
 *  GET /api/herdr/models?agent= says, the flags a pick becomes, what's
 *  remembered, and agent.start carrying them. */
class AgentLaunchTest {
    private class Memory : KeyValue {
        val map = HashMap<String, String>()
        override fun get(key: String) = map[key]
        override fun set(key: String, value: String?) { if (value == null) map.remove(key) else map[key] = value }
        override fun contains(key: String) = key in map
    }

    private lateinit var memory: Memory

    @Before fun setUp() {
        memory = Memory()
        AgentLaunchPrefs.store = memory
    }

    @After fun tearDown() {
        PendingTabs.clear()
        AgentsModel.startRetryMs = 500L
        AgentsModel.promptSettleMs = 30_000L
        AgentsModel.promptRetryMs = 500L
    }

    private fun catalog(text: String) = AgentLaunchCatalog.decode(JsonValue.parse(text))!!

    private val claude = """{
        "models":[
          {"id":"opus","label":"Opus","description":"Most capable"},
          {"id":"sonnet","label":"Sonnet"},
          {"id":"haiku","label":"Haiku","efforts":["low","high"],"defaultEffort":"low"},
          {"id":"instant","label":"Instant","efforts":[]}
        ],
        "efforts":["low","medium","high","xhigh","max"],
        "launch":{"model":["--model","{model}"],"effort":["--effort","{effort}"]}
    }"""

    private val codex = """{
        "models":[{"id":"gpt-5.1-codex","group":"openai"}],
        "efforts":["low","medium","high","xhigh"],
        "launch":{"model":["-m","{model}"],"effort":["-c","model_reasoning_effort={effort}"]}
    }"""

    @Test fun decodesAFullAnswer() {
        val c = catalog(claude)
        assertEquals(listOf("opus", "sonnet", "haiku", "instant"), c.models.map { it.id })
        assertEquals("Opus", c.models[0].title)
        assertEquals("Most capable", c.models[0].description)
        assertEquals(listOf("low", "high"), c.models[2].efforts)
        assertEquals("low", c.models[2].defaultEffort)
        assertEquals(listOf("--model", "{model}"), c.modelArgs)
        assertEquals(listOf("--effort", "{effort}"), c.effortArgs)
        assertTrue(c.canPickModel)
        assertTrue(c.canPickEffort(null))
        // A model with no label is shown by its id.
        assertEquals("gpt-5.1-codex", catalog(codex).models[0].title)
        assertEquals("openai", catalog(codex).models[0].group)
    }

    @Test fun anOldComputersAnswerStillDecodesWithNoPickers() {
        val c = catalog("""{"models":[{"id":"opus","label":"Opus"},{"id":"sonnet"}]}""")
        assertEquals(2, c.models.size)
        assertNull(c.modelArgs)
        assertNull(c.effortArgs)
        assertFalse(c.canPickModel)
        assertFalse(c.canPickEffort(null))
        assertEquals(emptyList<String>(), c.args(AgentLaunchPick("opus", "high")))
        // Not an object at all: nothing.
        assertNull(AgentLaunchCatalog.decode(JsonValue.parse("[1,2]")))
        assertNull(AgentLaunchCatalog.decode(null))
    }

    @Test fun anAgentThatCantBeStartedOnAModelHasNoLaunch() {
        val c = catalog("""{"models":[],"efforts":[]}""")
        assertFalse(c.canPickModel)
        assertFalse(c.canPickEffort(null))
        // A template without its slot is no template.
        val broken = catalog("""{"models":[{"id":"a"}],"efforts":["low"],"launch":{"model":["--model"],"effort":["--effort","{effort}"]}}""")
        assertNull(broken.modelArgs)
        assertEquals(listOf("--effort", "{effort}"), broken.effortArgs)
    }

    @Test fun aModelsOwnLevelsOverrideTheAgents() {
        val c = catalog(claude)
        assertEquals(listOf("low", "medium", "high", "xhigh", "max"), c.efforts(null))
        assertEquals(listOf("low", "medium", "high", "xhigh", "max"), c.efforts("opus"))
        assertEquals(listOf("low", "high"), c.efforts("haiku"))
        assertEquals(emptyList<String>(), c.efforts("instant"))
        assertFalse(c.canPickEffort("instant"))
        assertTrue(c.canPickEffort("haiku"))
        // A model the computer doesn't list: the agent's.
        assertEquals(c.efforts, c.efforts("gone"))
    }

    @Test fun argsSubstituteTheTemplates() {
        val c = catalog(claude)
        assertEquals(emptyList<String>(), c.args(AgentLaunchPick()))
        assertEquals(listOf("--model", "opus"), c.args(AgentLaunchPick("opus")))
        assertEquals(listOf("--effort", "max"), c.args(AgentLaunchPick(null, "max")))
        assertEquals(listOf("--model", "sonnet", "--effort", "high"), c.args(AgentLaunchPick("sonnet", "high")))
        val x = catalog(codex)
        assertEquals(
            listOf("-m", "gpt-5.1-codex", "-c", "model_reasoning_effort=xhigh"),
            x.args(AgentLaunchPick("gpt-5.1-codex", "xhigh")),
        )
    }

    @Test fun argsValidateTheModelAndTheLevel() {
        val c = catalog(claude)
        // Whitespace or control characters in a model id pass no model flag.
        assertEquals(emptyList<String>(), c.args(AgentLaunchPick("opus --dangerously-skip-permissions")))
        assertEquals(emptyList<String>(), c.args(AgentLaunchPick("opus\n")))
        assertEquals(emptyList<String>(), c.args(AgentLaunchPick("op\u0007us")))
        assertEquals(emptyList<String>(), c.args(AgentLaunchPick("")))
        // An id read as a flag passes no model flag either.
        assertEquals(emptyList<String>(), c.args(AgentLaunchPick("--dangerously-skip-permissions")))
        assertEquals(emptyList<String>(), c.args(AgentLaunchPick("-p")))
        assertFalse(AgentLaunchCatalog.validModelId("-m"))
        assertTrue(AgentLaunchCatalog.validModelId("gpt-5-mini"))
        assertTrue(AgentLaunchCatalog.validModelId("openrouter/deepseek/deepseek-v3.2:free"))
        // A level the model doesn't take passes no level flag.
        assertEquals(listOf("--model", "haiku"), c.args(AgentLaunchPick("haiku", "max")))
        assertEquals(listOf("--model", "instant"), c.args(AgentLaunchPick("instant", "low")))
        assertEquals(emptyList<String>(), c.args(AgentLaunchPick(null, "ultra")))
        assertEquals(listOf("--model", "haiku", "--effort", "high"), c.args(AgentLaunchPick("haiku", "high")))
    }

    @Test fun aRememberedPickIsKeptOnlyAsFarAsTheComputerHasIt() {
        val c = catalog(claude)
        assertEquals(AgentLaunchPick(), c.restore(null))
        assertEquals(AgentLaunchPick("opus", "max"), c.restore(AgentLaunchPick("opus", "max")))
        // A model no longer listed goes back to Default, its level checked against the agent's.
        assertEquals(AgentLaunchPick(null, "high"), c.restore(AgentLaunchPick("gone", "high")))
        assertEquals(AgentLaunchPick("haiku", null), c.restore(AgentLaunchPick("haiku", "max")))
        // An old computer: nothing to restore.
        assertEquals(AgentLaunchPick(), catalog("""{"models":[{"id":"opus"}]}""").restore(AgentLaunchPick("opus", "high")))
        // Picking another model keeps the level when it takes it.
        assertEquals(AgentLaunchPick("haiku", "high"), c.withModel(AgentLaunchPick("opus", "high"), "haiku"))
        assertEquals(AgentLaunchPick("haiku", null), c.withModel(AgentLaunchPick("opus", "max"), "haiku"))
    }

    @Test fun sectionsGroupByProviderAndSearch() {
        val c = catalog("""{"models":[
            {"id":"a/x","label":"X","group":"a"},{"id":"plain"},{"id":"b/y","label":"Y","group":"b","description":"fast"},{"id":"a/z","group":"a"}
        ]}""")
        assertEquals(listOf(null, "a", "b"), c.sections().map { it.first })
        assertEquals(listOf("a/x", "a/z"), c.sections()[1].second.map { it.id })
        assertEquals(listOf("b/y"), c.sections("FAST").flatMap { it.second }.map { it.id })
        assertEquals(listOf("a/x", "a/z"), c.sections("a/").flatMap { it.second }.map { it.id })
        assertTrue(c.sections("nothing").isEmpty())
    }

    @Test fun thePickIsRememberedPerAgent() {
        assertNull(AgentLaunchPrefs.load(AgentKind.Claude))
        AgentLaunchPrefs.save(AgentKind.Claude, AgentLaunchPick("opus", "high"))
        assertEquals("herdr.launch.claude", AgentLaunchPrefs.key(AgentKind.Claude))
        assertNotNull(memory.map["herdr.launch.claude"])
        assertEquals(AgentLaunchPick("opus", "high"), AgentLaunchPrefs.load(AgentKind.Claude))
        assertNull(AgentLaunchPrefs.load(AgentKind.Codex))
        // Back to Default forgets it.
        AgentLaunchPrefs.save(AgentKind.Claude, AgentLaunchPick())
        assertFalse("herdr.launch.claude" in memory.map)
        // Junk reads as nothing.
        memory.map["herdr.launch.pi"] = "not json"
        assertNull(AgentLaunchPrefs.load(AgentKind.Pi))
    }

    @Test fun theChoiceRestoresWhatTheComputerStillListsAndSavesPicks() {
        AgentLaunchPrefs.save(AgentKind.Claude, AgentLaunchPick("gone", "max"))
        var fetches = 0
        val choice = AgentLaunchChoice(AgentKind.Claude) { fetches++; catalog(claude) }
        assertFalse(choice.available)
        assertEquals(emptyList<String>(), choice.args)
        choice.load(CoroutineScope(Dispatchers.Unconfined))
        choice.load(CoroutineScope(Dispatchers.Unconfined))
        assertEquals(1, fetches)
        assertTrue(choice.available)
        assertEquals(AgentLaunchPick(null, "max"), choice.pick)
        assertEquals(listOf("--effort", "max"), choice.args)

        choice.chooseModel("haiku")
        assertEquals(AgentLaunchPick("haiku", null), choice.pick)
        choice.chooseEffort("high")
        assertEquals(listOf("--model", "haiku", "--effort", "high"), choice.args)
        assertEquals(AgentLaunchPick("haiku", "high"), AgentLaunchPrefs.load(AgentKind.Claude))
        choice.chooseEffort("max") // not one haiku takes
        assertEquals(AgentLaunchPick("haiku", null), choice.pick)

        // No answer: no pickers.
        val none = AgentLaunchChoice(AgentKind.Codex) { null }
        none.load(CoroutineScope(Dispatchers.Unconfined))
        assertFalse(none.available)
        assertEquals(emptyList<String>(), none.args)
    }

    @Test fun theCurrentModelAndLevelAreRead() {
        val c = catalog(claude.replace("\"models\":[", "\"current\":{\"model\":\" opus \",\"effort\":\"XHigh\"},\"models\":["))
        assertEquals(AgentLaunchCurrent("opus", "xhigh"), c.current)
        // Either may be missing; neither, or not an object, is nothing.
        assertEquals(AgentLaunchCurrent(null, "high"), catalog("""{"models":[],"current":{"effort":"high"}}""").current)
        assertEquals(AgentLaunchCurrent("claude-opus-5-5", null), catalog("""{"models":[],"current":{"model":"claude-opus-5-5","effort":""}}""").current)
        assertNull(catalog("""{"models":[],"current":{}}""").current)
        assertNull(catalog("""{"models":[],"current":"opus"}""").current)
        assertNull(catalog(claude).current)
    }

    @Test fun modelsAreNamedAndFoundByWhatTheAgentCallsThem() {
        val c = catalog("""{"models":[{"id":"opus","label":"Opus"},{"id":"opus[1m]","label":"Opus (1M)"},{"id":"sonnet"},{"id":"opusplan","label":"Opus Plan"}],"efforts":[]}""")
        assertEquals("opus", c.listed("opus")?.id)
        assertEquals("opus", c.listed("OPUS")?.id)
        assertEquals("opus", c.listed("claude-opus-5-5")?.id)
        assertEquals("opus[1m]", c.listed("claude-opus-5-5[1m]")?.id)
        assertEquals("opusplan", c.listed("opusplan")?.id)
        assertEquals("sonnet", c.listed("Sonnet 4.5")?.id)
        assertNull(c.listed("glm-4.6"))
        assertNull(c.listed(" "))
        // The list's name, else Claude's id read as a name, else the id.
        assertEquals("Opus", c.name("opus"))
        assertEquals("sonnet", c.name("sonnet"))
        assertEquals("Opus 5.5", c.name("claude-opus-5-5"))
        assertEquals("glm-4.6", c.name("glm-4.6"))
    }

    @Test fun defaultIsNamedForWhatItStarts() {
        val c = catalog(claude.replace("\"models\":[", "\"current\":{\"model\":\"claude-sonnet-4-5\",\"effort\":\"max\"},\"models\":["))
        // Claude's full id, read as a name.
        assertEquals("Sonnet 4.5", c.currentModelName)
        assertEquals("max", c.currentEffort(null))
        assertEquals("max", c.currentEffort("opus"))
        // A model that doesn't take the config's level: its own default.
        assertEquals("low", c.currentEffort("haiku"))
        assertNull(c.currentEffort("instant"))
        // No level in the config: the default model's own.
        val bare = catalog("""{"models":[{"id":"haiku","label":"Haiku","defaultEffort":"low"}],"efforts":["low","high"],"current":{"model":"haiku"}}""")
        assertEquals("Haiku", bare.currentModelName)
        assertEquals("low", bare.currentEffort(null))
        // A non-thinking default model hides the effort picker and reports no current effort.
        val pi = catalog("""{"models":[{"id":"magpie/auto/gemini-4-neon","label":"auto/gemini-4-neon","group":"magpie"},{"id":"magpie/orch","label":"orch","group":"magpie","efforts":[]}],"efforts":["off","low","xhigh"],"launch":{"model":["--model","{model}"],"effort":["--thinking","{effort}"]},"current":{"model":"magpie/orch","effort":"xhigh"}}""")
        assertEquals(emptyList<String>(), pi.efforts(null))
        assertFalse(pi.canPickEffort(null))
        assertNull(pi.currentEffort(null))
        assertEquals(emptyList<String>(), pi.args(AgentLaunchPick(null, "xhigh")))
        assertEquals(listOf("off", "low", "xhigh"), pi.efforts("magpie/auto/gemini-4-neon"))
        // agy: collapses per-level entries into model families with base IDs and maps current onto the family.
        val agyRaw = catalog(
            """{"models":[
                {"id":"gemini-4-neon-high","label":"Gemini 4 Neon (High)"},
                {"id":"gemini-4-neon-xhigh","label":"Gemini 4 Neon (XHigh)"},
                {"id":"gemini-4-neon-low","label":"Gemini 4 Neon (Low)"},
                {"id":"gemini-pro-orchestrator-neon","label":"Orchestrator (Neon)"},
                {"id":"claude-opus-5-5-low","label":"Claude Opus 5.5 (Low)"},
                {"id":"claude-opus-5-5-medium","label":"Claude Opus 5.5 (Medium)"}
            ],
            "efforts":["low","medium","high","xhigh","max"],
            "launch":{"model":["--model","{model}"],"effort":["--effort","{effort}"]},
            "current":{"model":"gemini-4-neon-xhigh","effort":"xhigh"}}""",
        )
        val agyChoice = AgentLaunchChoice(AgentKind.Agy) { agyRaw }
        agyChoice.load(CoroutineScope(Dispatchers.Unconfined))
        assertEquals("Gemini 4 Neon", agyChoice.modelLabel)
        assertEquals("gemini-4-neon", agyChoice.checkedModel)
        assertEquals("xhigh", agyChoice.effortLevel)
        assertEquals(listOf("low", "high", "xhigh"), agyChoice.efforts)
        agyChoice.chooseModel("claude-opus-5-5")
        assertEquals("medium", agyChoice.effortLevel)
        assertEquals(listOf("--model", "claude-opus-5-5"), agyChoice.args)
        agyChoice.chooseEffort("low")
        assertEquals(listOf("--model", "claude-opus-5-5", "--effort", "low"), agyChoice.args)
        agyChoice.chooseModel("gemini-pro-orchestrator-neon")
        assertEquals(emptyList<String>(), agyChoice.efforts)
        assertEquals(listOf("--model", "gemini-pro-orchestrator-neon"), agyChoice.args)
        // Cold loading preview with display-only current model (spaces, empty catalog) still shows real model & effort and upgrades once full arrives.
        AgentLaunchPrefs.save(AgentKind.Agy, AgentLaunchPick())
        val agyCold = catalog(
            """{"models":[],
            "efforts":["low","medium","high","xhigh","max"],
            "launch":{"model":["--model","{model}"],"effort":["--effort","{effort}"]},
            "current":{"model":"Gemini 4 Neon","effort":"xhigh"},
            "loading":true}""",
        )
        assertTrue(agyCold.loading)
        assertTrue(agyCold.canPickModel)
        val agyColdOnly = AgentLaunchChoice(AgentKind.Agy) { agyCold }
        agyColdOnly.load(CoroutineScope(Dispatchers.Unconfined))
        assertEquals("Gemini 4 Neon", agyColdOnly.modelLabel)
        assertEquals("Gemini 4 Neon", agyColdOnly.checkedModel)
        assertEquals("xhigh", agyColdOnly.effortLevel)
        assertFalse(agyColdOnly.offersDefault)
        assertEquals(emptyList<String>(), agyColdOnly.args)
        val agyUpgrade = AgentLaunchChoice(AgentKind.Agy, fetchFull = { agyRaw }) { agyCold }
        agyUpgrade.load(CoroutineScope(Dispatchers.Unconfined))
        assertEquals("Gemini 4 Neon", agyUpgrade.modelLabel)
        assertEquals("gemini-4-neon", agyUpgrade.checkedModel)
        assertEquals("xhigh", agyUpgrade.effortLevel)
        assertEquals(listOf("low", "high", "xhigh"), agyUpgrade.efforts)
        // An old computer: nothing known.
        assertNull(catalog(claude).currentModelName)
        assertNull(catalog(claude).currentEffort(null))
    }

    /** The login picked is remembered per agent, also past a model pick, and
     *  one the computer no longer has falls back to the default. */
    @Test fun theAccountIsRememberedWhileTheComputerHasIt() {
        val work = HerdrAccount.from(JsonValue.parse("""{"id":"a1","name":"Work","agent":"claude"}""")!!)!!
        assertNull(HerdrAccount.from(JsonValue.parse("""{"id":"","name":"Work","agent":"claude"}""")!!))
        var list = listOf(work)
        fun choice(agent: AgentKind) = AgentLaunchChoice(agent, listAccounts = { list }) { null }
        val c = choice(AgentKind.Claude).apply { devSet(catalog(claude)) }
        assertNull(c.account)
        c.chooseAccount(work)
        c.chooseModel("haiku")
        assertEquals(work, c.account)
        assertEquals(work, choice(AgentKind.Claude).account)
        assertNull(choice(AgentKind.Codex).account)
        list = emptyList()
        assertNull(c.account)
        list = listOf(work)
        c.chooseAccount(null)
        assertNull(choice(AgentKind.Claude).account)
        assertEquals("Claude (Work)", HerdrAccount.named("Claude", "Work"))
        assertEquals("Claude", HerdrAccount.named("Claude", null))
    }

    @Test fun theMenuNamesWhatTheAgentStartsOnInsteadOfDefault() = runBlocking {
        val c = catalog(claude.replace("\"models\":[", "\"current\":{\"model\":\"opus\",\"effort\":\"high\"},\"models\":["))
        val choice = AgentLaunchChoice(AgentKind.Claude) { c }
        // Before the answer: Default.
        assertNull(choice.modelLabel)
        assertNull(choice.effortLevel)
        choice.load(CoroutineScope(Dispatchers.Unconfined))
        assertEquals("Opus", choice.modelLabel)
        assertEquals("Opus", choice.defaultModelName)
        assertEquals("high", choice.effortLevel)
        // The brain menu checks what runs, not a Default row.
        assertEquals("opus", choice.checkedModel)
        assertEquals("high", choice.checkedEffort)
        assertFalse(choice.offersDefault)
        assertEquals(AgentLaunchPick(), choice.pick)
        assertEquals(emptyList<String>(), choice.args)
        // Picking what runs anyway is no pick: no flag.
        choice.chooseModel("opus")
        assertNull(choice.pick.model)
        choice.chooseModel("OPUS", custom = true)
        assertEquals(AgentLaunchPick(), choice.pick)
        choice.chooseEffort("low")
        assertEquals("low", choice.pick.effort)
        choice.chooseEffort("high")
        assertNull(choice.pick.effort)
        assertEquals(emptyList<String>(), choice.args)
        assertNull(AgentLaunchPrefs.load(AgentKind.Claude))
        choice.chooseModel("haiku")
        assertEquals("Haiku", choice.modelLabel)
        // high is one haiku takes, so the config's still applies.
        assertEquals("high", choice.effortLevel)
        choice.chooseModel("instant")
        assertNull(choice.effortLevel)
        choice.chooseEffort("low")
        assertNull(choice.effortLevel) // not one instant takes
        choice.chooseModel("sonnet")
        choice.chooseEffort("max")
        assertEquals("max", choice.effortLevel)
        assertEquals("max", choice.checkedEffort)
    }

    @Test fun aModelTheListLacksIsCheckedOverIt() {
        // Claude's config starts on a full id the list names by family: that row.
        val full = AgentLaunchChoice(AgentKind.Claude) { null }
        full.devSet(catalog(claude.replace("\"models\":[", "\"current\":{\"model\":\"claude-opus-5-5\"},\"models\":[")), AgentLaunchPick())
        assertEquals("claude-opus-5-5", full.checkedModel)
        assertEquals("opus", full.catalog!!.listed(full.checkedModel)?.id)
        assertEquals("Opus 5.5", full.modelLabel)
        assertFalse(full.offersDefault)
        // Another provider's: its own row, checked.
        val other = AgentLaunchChoice(AgentKind.Claude) { null }
        other.devSet(catalog(claude.replace("\"models\":[", "\"current\":{\"model\":\"glm-4.6\"},\"models\":[")), AgentLaunchPick())
        assertEquals("glm-4.6", other.checkedModel)
        assertNull(other.catalog!!.listed(other.checkedModel))
        // An old computer that doesn't say: the Default row, nothing checked.
        val old = AgentLaunchChoice(AgentKind.Claude) { null }
        old.devSet(catalog(claude), AgentLaunchPick())
        assertTrue(old.offersDefault)
        assertNull(old.checkedModel)
        assertNull(old.checkedEffort)
    }

    @Test fun aTypedModelIsKeptAsCustom() {
        val c = catalog(claude)
        val typed = c.withModel(AgentLaunchPick(null, "high"), "glm-4.6", custom = true)
        assertEquals(AgentLaunchPick("glm-4.6", "high", custom = true), typed)
        assertEquals(listOf("--model", "glm-4.6", "--effort", "high"), c.args(typed))
        // A listed id is never custom; a flag is never a model.
        assertEquals(AgentLaunchPick("opus", null), c.withModel(AgentLaunchPick(), "opus", custom = true))
        assertEquals(AgentLaunchPick(), c.withModel(AgentLaunchPick(), "-p", custom = true))
        // Remembered: a custom one survives, an unlisted uncustom one doesn't.
        val back = AgentLaunchPick.decode(typed.encoded())
        assertEquals(typed, back)
        assertEquals(typed, c.restore(back))
        assertEquals(AgentLaunchPick(null, "high"), c.restore(AgentLaunchPick("glm-4.6", "high")))
        assertFalse(AgentLaunchPick.decode(AgentLaunchPick("opus").encoded())!!.custom)
        // Shown by its id.
        val choice = AgentLaunchChoice(AgentKind.Claude) { c }
        choice.load(CoroutineScope(Dispatchers.Unconfined))
        choice.chooseModel("glm-4.6", custom = true)
        assertEquals("glm-4.6", choice.modelLabel)
        assertEquals("glm-4.6", choice.checkedModel)
        assertTrue(choice.pick.custom)
    }

    @Test fun shellWordsQuoteWhatNeedsIt() {
        assertEquals("--model", shellWord("--model"))
        assertEquals("model_reasoning_effort=high", shellWord("model_reasoning_effort=high"))
        assertEquals("'a b'", shellWord("a b"))
        assertEquals("'it'\\''s'", shellWord("it's"))
    }

    /** A computer that starts agents, answers the models question, and keeps the rpcs. */
    private class Mac : Backend {
        val rpcs = mutableListOf<JsonValue>()
        val gets = mutableListOf<String>()
        var models: String? = null
        override val displayName = "fake"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            if (method == "GET" && path.startsWith("/api/herdr/models")) {
                gets += path
                val m = models ?: return HttpResponse(404, emptyMap(), ByteArray(0))
                return HttpResponse(200, emptyMap(), m.toByteArray())
            }
            if (path != "/api/herdr/rpc") return HttpResponse(404, emptyMap(), ByteArray(0))
            val json = body?.let { JsonValue.parse(it) } ?: JsonValue.Null
            rpcs += json
            val out = when (json["method"]?.string) {
                "tab.create" -> JsonValue.of("result" to JsonValue.of("tab" to JsonValue.of("tab_id" to "t9"), "root_pane" to JsonValue.of("pane_id" to "p9")))
                else -> JsonValue.of("result" to JsonValue.of())
            }
            return HttpResponse(200, emptyMap(), out.encoded())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
            throw RelayError.NotConnected()
        override suspend fun socket(path: String): BackendSocket = throw RelayError.NotConnected()
        override suspend fun shutdown() {}
    }

    private val snap = HerdrSnapshot.from(
        JsonValue.parse(
            """{"workspaces":[{"workspace_id":"w1","label":"app","tab_count":1,"git_repo":true}],
            "tabs":[{"tab_id":"t9","workspace_id":"w1","label":"9"}],
            "panes":[{"pane_id":"p9","workspace_id":"w1","tab_id":"t9"}]}""",
        )!!,
    )

    @Test fun theModelsQuestionAndAgentStartCarryThePick() = runBlocking {
        AgentsModel.startRetryMs = 5L
        AgentsModel.promptRetryMs = 5L
        AgentsModel.promptSettleMs = 200L
        val mac = Mac()
        val m = AgentsModel(mac, CoroutineScope(Dispatchers.Unconfined)).apply { devShow(snap, live = false) }
        assertNull(m.launchCatalog(AgentKind.Codex))
        mac.models = codex
        val c = m.launchCatalog(AgentKind.Codex)!!
        assertEquals(listOf("/api/herdr/models?agent=codex", "/api/herdr/models?agent=codex"), mac.gets)
        assertTrue(c.canPickModel)

        val ws = snap.workspace("w1")!!
        val args = c.args(AgentLaunchPick("gpt-5.1-codex", "high"))
        m.newAgentTabAndPrompt(ws, "/r/app", AgentKind.Codex, worktree = false, prompt = "Hi", args = args)
        val start = mac.rpcs.last { it["method"]?.string == "agent.start" }["params"]
        assertEquals(listOf("-m", "gpt-5.1-codex", "-c", "model_reasoning_effort=high"), start?.get("args")?.array?.map { it.string })
        assertEquals("codex", start?.get("kind")?.string)

        // Default: no args at all, as before.
        m.newAgentTabAndPrompt(ws, "/r/app", AgentKind.Codex, worktree = false, prompt = "Hi")
        assertNull(mac.rpcs.last { it["method"]?.string == "agent.start" }["params"]?.get("args"))
    }

    @Test fun aPlainWorkspacesLazyChatOpensWithoutAWorktree() {
        val calls = mutableListOf<Pair<Boolean, String?>>()
        val launch = AgentLaunchChoice(AgentKind.Claude) { null }
        val t = PendingTabs.begin("app", "", null, agentName = "Claude", lazy = true, worktree = false, agent = AgentKind.Claude, launch = launch) { wt, prompt, _ ->
            calls += wt to prompt
            CreatedTab("p9")
        }
        assertFalse(t.wantsWorktree)
        assertTrue(calls.isEmpty())
        t.draft = "Hello"
        assertTrue(t.submit(CoroutineScope(Dispatchers.Unconfined)))
        assertEquals(listOf(false to "Hello"), calls)
    }

    @Test fun codexAstraPersistentEffortLaunchAndModelPicker() {
        val c = catalog(
            """{
                "models":[
                    {"id":"gpt-6.3-astra","label":"GPT-6.3-Astra","efforts":["low","medium","high","xhigh","max","ultra","persistent"],"defaultEffort":"medium"},
                    {"id":"gpt-6.2-astra","label":"GPT-6.2-Astra","efforts":["low","medium","high","xhigh","max","ultra"],"defaultEffort":"low"}
                ],
                "efforts":["low","medium","high","xhigh"],
                "launch":{"model":["-m","{model}"],"effort":["-c","model_reasoning_effort={effort}"]}
            }""",
        )
        assertEquals(listOf("low", "medium", "high", "xhigh", "max", "ultra", "persistent"), c.efforts("gpt-6.3-astra"))
        assertEquals(listOf("-m", "gpt-6.3-astra", "-c", "model_reasoning_effort=persistent"), c.args(AgentLaunchPick("gpt-6.3-astra", "persistent")))
        // Models without persistent drop the effort flag.
        assertEquals(listOf("-m", "gpt-6.2-astra"), c.args(AgentLaunchPick("gpt-6.2-astra", "persistent")))
        assertEquals("Persistent", launchEffortLabel("persistent"))
        assertEquals("Persistent", effortLabel("persistent"))
        assertEquals("Ultra", effortLabel("ultra"))

        val astra = ModelInfo.from(
            JsonValue.parse(
                """{"providerId":"codex","providerType":"acp","id":"gpt-6.3-astra","name":"GPT-6.3-Astra",
                "capabilities":{"reasoning":true,"reasoningLevels":["low","medium","high","xhigh","max","ultra","persistent"]}}""",
            ),
        )!!
        val plain = ModelInfo.from(
            JsonValue.parse(
                """{"providerId":"openai","providerType":"openai","id":"gpt-5.4","name":"GPT-5.4","capabilities":{"reasoning":true}}""",
            ),
        )!!
        assertEquals(listOf("low", "medium", "high", "xhigh", "max", "ultra", "persistent"), modelLevels(astra))
        assertFalse("persistent" in modelLevels(plain))
    }

    @Test fun perPanePermissionModeDecodingAndOverride() {
        val bypassPane = HerdrPane.from(JsonValue.parse("""{"pane_id":"p1","workspace_id":"w1","tab_id":"t1","agent":"claude","permission_mode":"bypass"}""")!!)!!
        assertEquals("bypass", bypassPane.permissionMode)
        assertTrue(bypassPane.supportsPermissionMode)
        assertTrue(bypassPane.canSetPermission)
        assertEquals("bypass", bypassPane.effectivePermissionMode)

        val sleepingCodex = HerdrPane.from(JsonValue.parse("""{"pane_id":"p2","workspace_id":"w1","tab_id":"t2","sleeping":true,"agent_session":{"agent":"codex","kind":"id","value":"s1"},"permission_mode":"ask"}""")!!)!!
        assertEquals("ask", sleepingCodex.permissionMode)
        assertTrue(sleepingCodex.supportsPermissionMode)
        assertTrue(sleepingCodex.canSetPermission)
        assertEquals("ask", sleepingCodex.effectivePermissionMode)

        val piPane = HerdrPane.from(JsonValue.parse("""{"pane_id":"p3","workspace_id":"w1","tab_id":"t3","agent":"pi","permission_mode":"ask"}""")!!)!!
        assertTrue(piPane.supportsPermissionMode)
        assertTrue(piPane.canSetPermission)
        assertEquals("ask", piPane.effectivePermissionMode)

        for (agent in listOf("agy", "omp", "opencode", "grok", "devin", "amp", "gemini", "codebuddy")) {
            val p = HerdrPane.from(JsonValue.parse("""{"pane_id":"p-$agent","workspace_id":"w1","tab_id":"t3","agent":"$agent","permission_mode":"bypass"}""")!!)!!
            assertTrue("$agent should support permission mode", p.supportsPermissionMode)
            assertTrue("$agent should allow setting permission", p.canSetPermission)
            assertEquals("bypass", p.effectivePermissionMode)
        }

        val shellPane = HerdrPane.from(JsonValue.parse("""{"pane_id":"p4","workspace_id":"w1","tab_id":"t4"}""")!!)!!
        assertFalse(shellPane.supportsPermissionMode)
        assertFalse(shellPane.canSetPermission)
        assertNull(shellPane.effectivePermissionMode)

        val c = catalog("""{"models":[{"id":"opus","label":"Opus"}],"efforts":["high"],"launch":{"model":["--model","{model}"]},"defaultPermissionMode":"bypass"}""")
        assertEquals("bypass", c.defaultPermissionMode)
        val choice = AgentLaunchChoice(AgentKind.Pi) { c }
        choice.devSet(c)
        assertTrue(choice.supportsPermissionMode)
        assertNull(choice.permissionMode)
        assertEquals("bypass", choice.effectivePermissionMode)
        // Explicit "ask" overrides host default "bypass".
        choice.choosePermissionMode("ask")
        assertEquals("ask", choice.permissionMode)
        assertEquals("ask", choice.effectivePermissionMode)
        // Fallback args helper handles all agents for both bypass and ask.
        assertEquals(listOf("--model", "opus", "--dangerously-skip-permissions"), AgentLaunchCatalog.applyPermissionMode("bypass", listOf("--model", "opus"), AgentKind.Claude))
        assertEquals(listOf("--model", "opus"), AgentLaunchCatalog.applyPermissionMode("ask", listOf("--model", "opus"), AgentKind.Claude))
        assertEquals(listOf("--model", "m1", "--dangerously-skip-permissions"), AgentLaunchCatalog.applyPermissionMode("bypass", listOf("--model", "m1"), AgentKind.Agy))
        assertEquals(listOf("--model", "opus", "--approve"), AgentLaunchCatalog.applyPermissionMode("bypass", listOf("--model", "opus"), AgentKind.Pi))
        assertEquals(listOf("--model", "opus", "--auto-approve"), AgentLaunchCatalog.applyPermissionMode("bypass", listOf("--model", "opus"), AgentKind.Omp))
        assertEquals(listOf("--approval-mode", "always-ask", "--model", "opus"), AgentLaunchCatalog.applyPermissionMode("ask", listOf("--model", "opus"), AgentKind.Omp))
        assertEquals(listOf("--auto"), AgentLaunchCatalog.applyPermissionMode("bypass", emptyList(), AgentKind.OpenCode))
        assertEquals(listOf("--always-approve"), AgentLaunchCatalog.applyPermissionMode("bypass", emptyList(), AgentKind.Grok))
        assertEquals(listOf("--permission-mode", "dangerous"), AgentLaunchCatalog.applyPermissionMode("bypass", emptyList(), AgentKind.Devin))
        assertEquals(listOf("--permission-mode", "auto"), AgentLaunchCatalog.applyPermissionMode("ask", emptyList(), AgentKind.Devin))
        assertEquals(listOf("--dangerously-allow-all"), AgentLaunchCatalog.applyPermissionMode("bypass", emptyList(), AgentKind.Amp))
    }

    @Test fun permissionModeIsRememberedPerAgentAndSurvivesModelChanges() {
        val ompCat = catalog("""{"models":[{"id":"auto/gemini-4-neon","label":"Gemini 4 Neon"}],"efforts":["low","high"],"launch":{"model":["--model","{model}"],"effort":["--thinking","{effort}"]},"defaultPermissionMode":"ask"}""")
        val claudeCat = catalog("""{"models":[{"id":"opus","label":"Opus"}],"efforts":["high"],"launch":{"model":["--model","{model}"]},"defaultPermissionMode":"ask"}""")

        // Picking permission mode on a new chat persists it per agent.
        val c1 = AgentLaunchChoice(AgentKind.Omp) { ompCat }
        c1.devSet(ompCat)
        assertNull(c1.permissionMode)
        assertEquals("ask", c1.effectivePermissionMode)
        c1.chooseModel("auto/gemini-4-neon")
        c1.choosePermissionMode("bypass")
        assertEquals("bypass", AgentLaunchPrefs.loadPermissionMode(AgentKind.Omp))
        assertNull(AgentLaunchPrefs.loadPermissionMode(AgentKind.Claude))

        // Next new omp chat restores "bypass" even when host defaultPermissionMode is "ask".
        val c2 = AgentLaunchChoice(AgentKind.Omp) { ompCat }
        assertEquals("bypass", c2.permissionMode)
        c2.devSet(ompCat)
        assertEquals("bypass", c2.permissionMode)
        assertEquals("bypass", c2.effectivePermissionMode)
        assertEquals("auto/gemini-4-neon", c2.pick.model)

        // Resetting model back to default preserves remembered permission mode.
        c2.chooseModel(null)
        assertEquals("bypass", AgentLaunchPrefs.loadPermissionMode(AgentKind.Omp))

        // Other agents stay unaffected.
        val cl = AgentLaunchChoice(AgentKind.Claude) { claudeCat }
        cl.devSet(claudeCat)
        assertNull(cl.permissionMode)
        assertEquals("ask", cl.effectivePermissionMode)

        // Running omp pane (whose agent_session reports "pi") resolves permissionAgentKind to "omp".
        val ompPane = HerdrPane.from(JsonValue.parse("""{"pane_id":"p-omp","workspace_id":"w1","tab_id":"t1","agent":"omp","agent_session":{"agent":"pi","kind":"file","value":"/tmp/s.jsonl"},"permission_mode":"bypass"}""")!!)!!
        assertEquals("omp", ompPane.permissionAgentKind)
        AgentLaunchPrefs.savePermissionMode(ompPane.permissionAgentKind!!, "ask")
        val c3 = AgentLaunchChoice(AgentKind.Omp) { ompCat }
        c3.devSet(ompCat)
        assertEquals("ask", c3.permissionMode)
        assertEquals("ask", c3.effectivePermissionMode)
    }

    @Test fun claudeAutoPermissionModePreservedAndStrippedOnSwitch() {
        val autoPane = HerdrPane.from(JsonValue.parse("""{"pane_id":"p-auto","workspace_id":"w1","tab_id":"t1","agent":"claude","permission_mode":"auto"}""")!!)!!
        assertEquals("auto", autoPane.permissionMode)
        assertEquals("auto", autoPane.effectivePermissionMode)
        assertTrue(autoPane.canSetPermission)
        assertEquals("shield.lefthalf.filled", permissionSymbol("auto"))
        assertEquals("checkmark.shield", permissionSymbol("ask"))
        assertEquals("shield.slash", permissionSymbol("bypass"))

        val sub = permissionSubmenuItem(autoPane, busy = false) {}
        assertEquals("shield.lefthalf.filled", sub.symbol)
        val children = requireNotNull(sub.children)
        assertEquals(listOf("Auto mode", "Ask every time", "Full access"), children.map { it.title })
        assertTrue(children[0].checked)
        assertFalse(children[0].enabled)
        assertFalse(children[1].checked)
        assertTrue(children[1].enabled)
        assertFalse(children[2].checked)
        assertTrue(children[2].enabled)

        assertEquals(
            listOf("--model", "opus"),
            AgentLaunchCatalog.applyPermissionMode("ask", listOf("--permission-mode", "auto", "--model", "opus"), AgentKind.Claude),
        )
        assertEquals(
            listOf("--model", "opus", "--dangerously-skip-permissions"),
            AgentLaunchCatalog.applyPermissionMode("bypass", listOf("--permission-mode=auto", "--model", "opus"), AgentKind.Claude),
        )
    }

    // An empty list says why (Discord: jym); one that came, or that is still
    // on its way, has nothing to say.
    @Test fun anEmptyListSaysWhy() {
        val why = """"problem":{"code":"failed","command":"omp models --json","detail":"addon is 19.8.6"}"""
        fun problem(j: String) = AgentLaunchCatalog.decode(JsonValue.parse(j))!!.problem
        assertEquals("“omp models --json” failed: addon is 19.8.6", problem("""{"models":[],$why}""")!!.text)
        assertEquals("“agy” isn't installed there", problem("""{"models":[],"problem":{"code":"missing","command":"agy models"}}""")!!.text)
        assertEquals("“agy models” took too long", problem("""{"models":[],"problem":{"code":"timeout","command":"agy models"}}""")!!.text)
        assertEquals("“agy models” listed no models", problem("""{"models":[],"problem":{"code":"empty","command":"agy models"}}""")!!.text)
        assertNull(problem("""{"models":[],"loading":true,$why}"""))
        assertNull(problem("""{"models":[{"id":"m"}],$why}"""))
        assertNull(problem("""{"models":[],"problem":"no"}"""))
        assertNull(problem("""{"models":[]}"""))
    }
}
