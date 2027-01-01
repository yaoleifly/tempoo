package me.yetone.alma.settings

import me.yetone.alma.chat.ModelGroup
import me.yetone.alma.chat.ModelInfo
import me.yetone.alma.networking.AppSettings
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/** Settings → Tool Model and Live translation → Model (Discord: ajian; iOS
 *  BackgroundModelTests): what is read from the computer's settings and what
 *  goes back. */
class BackgroundModelTest {
    private val list = JsonValue.parse(
        """[{"providerId":"claude","providerName":"Claude Code","providerType":"acp","id":"opus","name":"Opus"},
            {"providerId":"openai","providerName":"OpenAI","providerType":"openai","id":"gpt-5.5-mini","name":"GPT-5.5 mini"},
            {"providerId":"m","providerName":"Magpie","providerType":"custom","id":"deepseek/v4-flash","name":"DeepSeek V4 Flash · DeepSeek"}]""",
    )!!.array!!.mapNotNull { ModelInfo.from(it) }

    private fun settings(json: String) = AppSettings.from(JsonValue.parse(json))

    @Test
    fun readFromTheComputersSettings() {
        val none = settings("""{"toolModel":{},"liveTranslation":{"source":"auto"}}""")
        assertNull(none.toolModel)
        assertNull(none.translationModel)
        val cleared = settings("""{"toolModel":{"model":""},"liveTranslation":{"model":""}}""")
        assertNull("\"\" is none, as the computer reads it", cleared.toolModel)
        assertNull(cleared.translationModel)
        val set = settings("""{"toolModel":{"model":"openai:gpt-5.5-mini"},"liveTranslation":{"model":"m:deepseek/v4-flash"}}""")
        assertEquals("openai:gpt-5.5-mini", BackgroundModel.Tool.of(set))
        assertEquals("m:deepseek/v4-flash", BackgroundModel.Translation.of(set))
    }

    @Test
    fun anAgentIsNotOffered() {
        assertEquals(listOf("openai:gpt-5.5-mini", "m:deepseek/v4-flash"), BackgroundModel.offered(list).map { it.id })
    }

    @Test
    fun theValueShown() {
        var s = AppSettings.from(null)
        assertEquals("Automatic", BackgroundModel.Tool.value(s, list))
        assertEquals("Tool model", BackgroundModel.Translation.value(s, list))
        s = BackgroundModel.Tool.put(s, "m:deepseek/v4-flash")
        assertEquals("DeepSeek V4 Flash", BackgroundModel.Tool.value(s, list))
        assertEquals("each has its own", "Tool model", BackgroundModel.Translation.value(s, list))
        s = BackgroundModel.Tool.put(s, "p:not/listed:free")
        assertEquals("a model the chats don't list keeps its id", "not/listed:free", BackgroundModel.Tool.value(s, list))
    }

    @Test
    fun theModelSheetsGroups() {
        assertEquals(
            listOf("favorites", "provider:Claude Code", "provider:Magpie", "provider:OpenAI"),
            ModelGroup.of(list, listOf("openai:gpt-5.5-mini", "gone:x"), "").map { it.key },
        )
        assertEquals(listOf("m:deepseek/v4-flash"), ModelGroup.of(list, emptyList(), " FLASH ").flatMap { g -> g.models.map { it.id } })
    }

    /** One key only: the group's others, the translation's languages, stay. */
    @Test
    fun onlyTheModelIsSent() {
        assertEquals(JsonValue.parse("""{"toolModel":{"model":"openai:gpt-5.5-mini"}}"""), BackgroundModel.Tool.body("openai:gpt-5.5-mini"))
        assertEquals(JsonValue.parse("""{"liveTranslation":{"model":""}}"""), BackgroundModel.Translation.body(null))
    }
}
