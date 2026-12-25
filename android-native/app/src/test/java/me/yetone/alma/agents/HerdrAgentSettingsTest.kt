package me.yetone.alma.agents

import me.yetone.alma.chat.ContextUsage
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** A running Claude chat's model and level, read against the picker's list:
 *  the transcript, then what the session started on, then Claude's config;
 *  sessions routed to another provider too (Discord: caleas_). */
class HerdrAgentSettingsTest {
    private fun settings(json: String) = HerdrAgentSettings.from(JsonValue.parse(json))
    private fun session(json: String, server: AgentLaunchCatalog? = null) = AgentSessionModels(server, settings(json))
    private fun ids(s: AgentSessionModels) = s.catalog.models.map { it.id }
    private fun names(s: AgentSessionModels) = s.catalog.models.map { it.title }

    private val claude = AgentLaunchCatalog.decode(
        JsonValue.parse(
            """{"models":[{"id":"opus","label":"Opus"},{"id":"sonnet","label":"Sonnet"},{"id":"haiku","label":"Haiku","efforts":["low","high"],"defaultEffort":"low"},
                {"id":"opus[1m]","label":"Opus (1M context)"},{"id":"opusplan","label":"Opus Plan Mode"}],
               "efforts":["low","medium","high","xhigh","max"],
               "launch":{"model":["--model","{model}"],"effort":["--effort","{effort}"]},
               "current":{"model":"opus","effort":"xhigh"}}""",
        ),
    )

    @Test fun anOlderComputerThatListsNothingGetsClaudesAliases() {
        val s = session("""{"model":"claude-opus-5-5","effort":"high"}""")
        assertEquals(listOf("fable", "opus", "sonnet", "haiku"), ids(s))
        assertEquals(listOf("low", "medium", "high", "xhigh", "max"), s.efforts)
        // The transcript's model, checked by its family's alias, named as Claude says it.
        assertEquals("opus", s.checkedModel)
        assertEquals("Opus 5.5", s.modelLabel)
        assertEquals("high", s.effort)
        assertEquals("high", s.effortLevel)
    }

    @Test fun theComputersListIsUsedAndItsWideModelChecked() {
        val s = session("""{"model":"claude-opus-5-5[1m]","effort":"max"}""", claude)
        assertEquals("opus[1m]", s.checkedModel)
        assertEquals("Opus 5.5 (1M)", s.modelLabel)
        // A printed name finds its alias too.
        assertEquals("sonnet", session("""{"model":"Sonnet 4.5"}""", claude).checkedModel)
        assertEquals("opusplan", session("""{"model":"opusplan"}""", claude).checkedModel)
        assertEquals("Opus Plan Mode", session("""{"model":"opusplan"}""", claude).modelLabel)
    }

    /** A computer that lists what Claude Code's own /model has (X: @liukaybee). */
    private val versions = AgentLaunchCatalog.decode(
        JsonValue.parse(
            """{"models":[{"id":"opus","label":"Opus 5.6"},{"id":"sonnet","label":"Sonnet 5.6"},{"id":"claude-sonnet-5-5","label":"Sonnet 5.5"},
                {"id":"haiku","label":"Haiku 4.5"},{"id":"opusplan","label":"Opus Plan Mode"},{"id":"opus[1m]","label":"Opus (1M context)"}],
               "efforts":["low"],"launch":{"model":["--model","{model}"],"effort":["--effort","{effort}"]}}""",
        ),
    )

    @Test fun anAliasNamedByItsVersionIsCheckedForThatVersionOnly() {
        for ((inUse, want) in listOf(
            "claude-sonnet-5-6" to "sonnet", "claude-sonnet-5-5" to "claude-sonnet-5-5", "Sonnet 5.6" to "sonnet",
            "claude-sonnet-5-6-20260901" to "sonnet", "claude-opus-5-6[1m]" to "opus[1m]", "claude-opus-5-5[1m]" to "opus[1m]",
            "claude-haiku-4-5@20251001" to "haiku", "us.anthropic.claude-haiku-4-5-20251001-v1:0" to "haiku", "sonnet" to "sonnet",
            // A version the computer doesn't list is itself, never another.
            "claude-opus-5-5" to "claude-opus-5-5", "claude-sonnet-4-5-20250929" to "claude-sonnet-4-5-20250929", "claude-haiku-5-5" to "claude-haiku-5-5",
        )) {
            assertEquals(inUse, want, session("""{"model":"$inUse"}""", versions).checkedModel)
        }
        assertEquals("Opus 5.5", session("""{"model":"claude-opus-5-5"}""", versions).modelLabel)
        assertEquals("Sonnet 5.6", session("""{"models":{"start":"sonnet"}}""", versions).modelLabel)
    }

    @Test fun aConfiguredModelAnAliasIsNamedByIsNotListedTwice() {
        val s = session("""{"model":"claude-opus-5-6","models":{"aliases":{},"configured":["claude-opus-5-6","claude-opus-5-5","kiro/claude-opus-5-6"]}}""", versions)
        assertEquals(listOf("Opus 5.6", "Sonnet 5.6", "Sonnet 5.5", "Haiku 4.5", "Opus Plan Mode", "Opus (1M context)", "Opus 5.5", "kiro/claude-opus-5-6"), names(s))
        assertEquals("opus", s.checkedModel)
        // An alias pointed at a version is still the one checked.
        assertEquals("opus", session("""{"model":"claude-sonnet-4-5","models":{"aliases":{"opus":"claude-sonnet-4-5"}}}""", versions).checkedModel)
    }

    @Test fun anotherProvidersModelIsItsOwnCheckedRow() {
        val s = session("""{"model":"glm-4.6"}""")
        assertEquals("glm-4.6", s.checkedModel)
        assertNull(s.catalog.listed("glm-4.6"))
        assertEquals("glm-4.6", s.modelLabel)
    }

    @Test fun aliasesAreNamedWithWhatTheyRun() {
        val s = session("""{"model":"glm-4.6","models":{"aliases":{"sonnet":"glm-4.6","haiku":"glm-4.5-air"},"configured":["kimi-k2","GLM-4.6"]}}""")
        assertEquals(listOf("Fable", "Opus", "Sonnet → glm-4.6", "Haiku → glm-4.5-air", "kimi-k2"), names(s))
        assertEquals("sonnet", s.checkedModel)
    }

    @Test fun anAliasTheHostNamedIsNotNamedOver() {
        val host = AgentLaunchCatalog.decode(JsonValue.parse("""{"models":[{"id":"sonnet","label":"Sonnet · glm-4.6"}]}"""))
        assertEquals(listOf("Sonnet · glm-4.6"), names(session("""{"model":"glm-4.6","models":{"aliases":{"sonnet":"glm-4.6"}}}""", host)))
    }

    /** `modelPicker` with `replaceBuiltInOptions` (Discord: runtu). */
    @Test fun aListThatReplacesTheAliasesIsTheWholeList() {
        val host = AgentLaunchCatalog.decode(JsonValue.parse("""{"models":[{"id":"glm-5.2","label":"GLM 5.2"},{"id":"qwen-4"}]}"""))
        val s = session("""{"model":"kimi-k2","models":{"aliases":{},"configured":["kimi-k2"]}}""", host)
        assertEquals(listOf("GLM 5.2", "qwen-4"), names(s))
        assertEquals("kimi-k2", s.checkedModel)
    }

    @Test fun aMappedAliasIsNotCheckedByItsFamilyName() {
        val s = session("""{"model":"claude-sonnet-4-5","models":{"aliases":{"sonnet":"glm-4.6"}}}""")
        assertEquals("claude-sonnet-4-5", s.checkedModel)
        assertEquals("Sonnet 4.5", s.modelLabel)
    }

    @Test fun beforeAnyReplyWhatTheSessionStartedOn() {
        // models.start and models.effort: what it was started with.
        val s = session("""{"model":null,"effort":null,"models":{"start":"sonnet","effort":"MAX","default":"claude-sonnet-4-5"}}""", claude)
        assertEquals("sonnet", s.model)
        assertEquals("sonnet", s.checkedModel)
        assertEquals("Sonnet", s.modelLabel)
        assertEquals("max", s.effort)
        // An older computer: the start model it did send.
        val old = session("""{"model":null,"models":{"aliases":{},"configured":["deepseek-chat"],"default":"deepseek-chat"}}""")
        assertEquals("deepseek-chat", old.checkedModel)
        // The transcript wins over both.
        val replied = session("""{"model":"claude-opus-5-5","effort":"low","models":{"start":"sonnet","effort":"max"}}""", claude)
        assertEquals("claude-opus-5-5", replied.model)
        assertEquals("opus", replied.checkedModel)
        assertEquals("low", replied.effort)
    }

    @Test fun nothingKnownFallsBackToClaudesConfigThenDefault() {
        val s = session("""{"model":null}""", claude)
        // What Claude's config starts on is checked, never a Default row.
        assertEquals("opus", s.checkedModel)
        assertEquals("Opus", s.modelLabel)
        assertNull(s.effort)
        assertEquals("xhigh", s.effortLevel)
        assertEquals("xhigh", s.checkedEffort)
        // A computer that says nothing at all: "Default", nothing checked.
        val bare = session("""{"model":null}""")
        assertNull(bare.checkedModel)
        assertNull(bare.checkedEffort)
        assertNull(bare.modelLabel)
        assertNull(bare.effortLevel)
        // An older Mac's notice: no settings at all.
        assertFalse(HerdrAgentSettings.from(null).known)
        assertTrue(settings("""{"model":null}""").known)
    }

    @Test fun defaultAndAutoAreDefault() {
        val s = session("""{"model":"default","effort":"auto","models":{"start":"sonnet","effort":"max"}}""", claude)
        assertNull(s.model)
        assertEquals("the model default runs", "opus", s.checkedModel)
        assertEquals("Opus", s.modelLabel)
        assertNull(s.effort)
        assertEquals("xhigh", s.effortLevel)
        assertEquals("auto: the level it runs at", "xhigh", s.checkedEffort)
    }

    @Test fun theLevelsFollowTheListedModel() {
        val s = session("""{"model":"claude-haiku-4-5"}""", claude)
        assertEquals("haiku", s.checkedModel)
        assertEquals(listOf("low", "high"), s.efforts)
        // Claude's config level isn't one haiku takes: haiku's own default.
        assertEquals("low", s.effortLevel)
        assertEquals("low", s.checkedEffort)
    }

    @Test fun picksBecomeClaudesCommands() {
        assertEquals("/model opus", AgentSessionModels.modelCommand("opus", false))
        assertEquals("/model default", AgentSessionModels.modelCommand(null, false))
        assertEquals("/model glm-4.6", AgentSessionModels.modelCommand("  glm-4.6\n", true))
        assertNull(AgentSessionModels.modelCommand("glm 4.6", true))
        assertNull(AgentSessionModels.modelCommand("-p", false))
        assertEquals("/effort high", AgentSessionModels.effortCommand("high"))
        assertEquals("/effort auto", AgentSessionModels.effortCommand(null))
    }

    @Test fun aSessionPickSendsAndAssumes() {
        val chat = AgentChatModel("p1")
        val sent = mutableListOf<String>()
        val pick = AgentSessionPick({ claude }, chat) { command, _ -> sent += command }
        pick.devSet(claude)
        assertTrue(pick.available)
        assertEquals("Opus", pick.modelLabel)
        assertEquals("Opus", pick.defaultModelName)
        assertEquals("xhigh", pick.defaultEffort)
        assertEquals("opus", pick.checkedModel)
        assertEquals("xhigh", pick.checkedEffort)
        // A running chat has no Default row; a typed id gets Claude's note.
        assertFalse(pick.offersDefault)
        assertNotNull(pick.customNote)
        // A chat whose computer sends no settings: the notice.
        assertTrue(pick.outdated)
        pick.chooseModel("sonnet")
        pick.chooseEffort("max")
        assertEquals(listOf("/model sonnet", "/effort max"), sent)
        assertEquals("sonnet", pick.checkedModel)
        assertEquals("Sonnet", pick.modelLabel)
        assertEquals("max", pick.checkedEffort)
        pick.chooseModel(null)
        pick.chooseEffort(null)
        assertEquals("/model default", sent[2])
        assertEquals("/effort auto", sent[3])
        // Back on Claude's own: what that runs is checked.
        assertEquals("opus", pick.checkedModel)
        assertEquals("xhigh", pick.checkedEffort)
        assertEquals("Opus", pick.modelLabel)
        // A typed id goes as is and nothing is assumed: Claude checks it first.
        pick.chooseModel("glm-4.6", custom = true)
        assertEquals("/model glm-4.6", sent[4])
        assertEquals("opus", pick.checkedModel)
    }

    @Test fun anAliasPickAssumesWhatItRuns() {
        val chat = AgentChatModel("p1")
        val pick = AgentSessionPick({ null }, chat) { _, _ -> }
        // An older computer: Claude's aliases, there before any answer.
        assertTrue(pick.available)
        assertEquals(listOf("fable", "opus", "sonnet", "haiku"), pick.catalog.models.map { it.id })
        assertNull(pick.modelLabel)
        pick.chooseModel("opus")
        assertEquals("opus", pick.checkedModel)
    }

    @Test fun customModelIds() {
        assertEquals("glm-4.6", HerdrAgentSettings.customModel("  glm-4.6\n"))
        assertNull(HerdrAgentSettings.customModel("  "))
        assertNull(HerdrAgentSettings.customModel("glm 4.6"))
    }

    /** agy lists a model once per level; a running agy chat's menu lists
     *  each once and its levels beside it (X: @liukaybee). */
    @Test fun agyListsEachModelOnceWithItsLevels() {
        val agy = AgentLaunchCatalog.decode(
            JsonValue.parse(
                """{"models":[{"id":"gemini-4-neon-xhigh","label":"Gemini 4 Neon (XHigh)"},{"id":"gemini-4-neon-high","label":"Gemini 4 Neon (High)"},
                    {"id":"gemini-4-neon-low","label":"Gemini 4 Neon (Low)"},{"id":"gemini-4-carbon-medium","label":"Gemini 4 Carbon (Medium)"},
                    {"id":"gemini-4-carbon-high","label":"Gemini 4 Carbon (High)"},{"id":"orchestrator","label":"Orchestrator (Neon/Carbon/Argon)"},
                    {"id":"claude-opus-5-5-low"}],
                   "efforts":["low","medium","high","xhigh","max"],
                   "launch":{"model":["--model","{model}"],"effort":["--effort","{effort}"]}}""",
            ),
        )
        val s = AgentAgyModels(agy, settings("""{"model":"Gemini 4 Neon","effort":"low"}"""))
        assertEquals(listOf("Gemini 4 Neon", "Gemini 4 Carbon", "Orchestrator (Neon/Carbon/Argon)", "claude-opus-5-5"), s.catalog.models.map { it.title })
        assertEquals(listOf("gemini-4-neon-low", "gemini-4-carbon-high", "orchestrator", "claude-opus-5-5-low"), s.catalog.models.map { it.id })
        assertEquals("gemini-4-neon-low", s.checkedModel)
        assertEquals("Gemini 4 Neon", s.modelLabel)
        assertEquals(listOf("low", "high", "xhigh"), s.efforts)
        assertEquals("low", s.checkedEffort)
        val byID = AgentAgyModels(agy, settings("""{"model":"gemini-4-carbon","effort":"medium"}"""))
        assertEquals("gemini-4-carbon-medium", byID.checkedModel)
        assertEquals(listOf("medium", "high"), byID.efforts)
        val none = AgentAgyModels(agy, settings("""{"model":"Orchestrator (Neon/Carbon/Argon)"}"""))
        assertEquals("orchestrator", none.checkedModel)
        assertEquals(emptyList<String>(), none.efforts)
        val other = AgentAgyModels(agy, settings("""{"model":"Gemini 9","effort":"high"}"""))
        assertEquals("Gemini 9", other.checkedModel)
        assertEquals("Gemini 9", other.modelLabel)
        assertEquals(AgentAgyModels.LEVELS, other.efforts)
        assertEquals("gemini-4-neon", AgentAgyModels.base("gemini-4-neon-xhigh"))
        assertEquals("orchestrator", AgentAgyModels.base("orchestrator"))
    }

    @Test fun theContextIsReadWhereTheComputerSaysIt() {
        val full = settings("""{"model":"gpt-6-codex","contextTokens":22689,"contextWindow":272000}""")
        assertEquals(22689, full.contextTokens)
        assertEquals(272000, full.contextWindow)
        // Claude's transcript names no window; right after compacting nobody knows the count.
        val claudes = settings("""{"model":"claude-opus-5-5","contextTokens":48210}""")
        assertEquals(48210, claudes.contextTokens)
        assertNull(claudes.contextWindow)
        assertNull(settings("""{"model":"claude-opus-5-5","contextTokens":null}""").contextTokens)
        assertNull(settings("""{"contextTokens":0,"contextWindow":0}""").contextTokens)
    }

    @Test fun theCountBesideSendIsShort() {
        assertEquals("812", ContextUsage.brief(812))
        assertEquals("48K", ContextUsage.brief(48210))
        assertEquals("999K", ContextUsage.brief(999_499))
        assertEquals("1M", ContextUsage.brief(999_500))
        assertEquals("1.2M", ContextUsage.brief(1_210_000))
    }
}
