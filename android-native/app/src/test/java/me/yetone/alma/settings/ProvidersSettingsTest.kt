package me.yetone.alma.settings

import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

/** Settings → Providers: what GET /api/providers gives, and what Add sends (X: @iamforu_). */
class ProvidersSettingsTest {
    private fun parse(s: String) = ProviderConfig.from(JsonValue.parse(s)!!)!!

    @Test fun readsAProviderWithoutItsKey() {
        val p = parse("""{"id":"openai","name":"OpenAI","type":"openai","apiKey":"sk-abcdefgh1234","baseURL":"https://api.openai.com/v1","enabled":false,"models":["gpt-5",{"id":"o3"}]}""")
        assertEquals("OpenAI", p.name)
        assertFalse(p.enabled)
        assertEquals(listOf("gpt-5", "o3"), p.models)
        assertTrue(p.hasKey)
        assertEquals("1234", p.keyHint)
        assertFalse(p.toString().contains("sk-abcdefgh1234"))
    }

    @Test fun aShortKeyGivesNoHintAndDefaultsFillIn() {
        val p = parse("""{"id":"ollama","apiKey":"ollama"}""")
        assertEquals("ollama", p.name)
        assertTrue(p.enabled)
        assertTrue(p.hasKey)
        assertEquals("", p.keyHint)
        assertFalse(parse("""{"id":"x"}""").hasKey)
        assertNull(ProviderConfig.from(JsonValue.parse("""{"name":"no id"}""")!!))
    }

    @Test fun modelRowsListTheProvidersOwnThenTheRest() {
        val p = parse(
            """{"id":"or","type":"openrouter","models":["a","c","z"],"availableModels":[
               {"id":"a","name":"Model A"},{"id":"b","name":"b"},{"id":"a","name":"dup"},
               {"id":"c","name":"C","isManual":true},{"id":""}]}""",
        )
        val rows = p.modelRows
        assertEquals(listOf("a", "b", "c", "z"), rows.map { it.id })
        assertEquals("Model A", rows[0].name)
        assertNull(rows[1].name)
        assertTrue(rows[2].manual)
        assertFalse(rows[3].manual)
        assertEquals(4, p.available.size)
    }

    @Test fun addOffersWhatIsNotSetUpThenCustom() {
        val existing = listOf(parse("""{"id":"openai"}"""), parse("""{"id":"magpie"}"""))
        val kinds = ProviderKind.offered(existing)
        assertFalse(kinds.any { it.id == "openai" || it.id == "magpie" })
        assertEquals(ProviderKind.custom, kinds.last())
        assertEquals("anthropic", kinds.first().id)
    }

    @Test fun createBodyMatchesTheDesktop() {
        val openai = ProviderKind.predefined.first { it.id == "openai" }
        val b = openai.createBody("OpenAI", " sk-1 ", "https://api.openai.com/v1", "openai-chat")
        assertEquals("openai", b["id"]?.string)
        assertEquals("sk-1", b["apiKey"]?.string)
        assertEquals("https://api.openai.com/v1", b["baseURL"]?.string)
        assertEquals(true, b["enabled"]?.bool)
        assertEquals(0, b["models"]?.array?.size)
        assertNull(b["apiFormat"])

        val anthropic = ProviderKind.predefined.first { it.id == "anthropic" }.createBody("Anthropic", "k", "", "")
        assertNull(anthropic["baseURL"])

        val custom = ProviderKind.custom.createBody(" Mine ", "", "http://h/v1", "")
        assertNull(custom["id"])
        assertEquals("Mine", custom["name"]?.string)
        assertEquals("openai-chat", custom["apiFormat"]?.string)

        assertEquals("magpie-alma", ProviderKind.predefined.first { it.id == "magpie" }.createBody("Magpie", "", "", "")["apiKey"]?.string)
        assertEquals("ollama", ProviderKind.predefined.first { it.id == "ollama" }.createBody("Ollama", "", "", "")["apiKey"]?.string)
    }

    @Test fun addNeedsANameAKeyAndAnAddressWhereTheyApply() {
        val openai = ProviderKind.predefined.first { it.id == "openai" }
        assertFalse(ProviderKind.canAdd(openai, "", "", openai.baseURL))
        assertTrue(ProviderKind.canAdd(openai, "", "sk", openai.baseURL))
        val azure = ProviderKind.predefined.first { it.id == "azure" }
        assertFalse(ProviderKind.canAdd(azure, "", "k", " "))
        assertTrue(ProviderKind.canAdd(azure, "", "k", "https://x"))
        val ollama = ProviderKind.predefined.first { it.id == "ollama" }
        assertTrue(ProviderKind.canAdd(ollama, "", "", ollama.baseURL))
        assertFalse(ProviderKind.canAdd(ProviderKind.custom, " ", "", "http://h"))
        assertFalse(ProviderKind.canAdd(ProviderKind.custom, "Mine", "", ""))
        assertTrue(ProviderKind.canAdd(ProviderKind.custom, "Mine", "", "http://h"))
    }

    @Test fun pageStringsAreTranslated() {
        val t = L10n.Table().apply {
            for (f in listOf("zh-Hans.strings", "zh-Hans.android.strings")) load(File("src/main/assets/l10n/$f").readText())
        }
        assertEquals("提供商", t.lookup("Providers"))
        assertEquals("添加提供商", t.lookup("Add provider"))
        assertEquals("模型（3/10）", t.lookup("Models (3/10)"))
        assertEquals("已连接 · 120 ms", t.lookup("Connected · 120 ms"))
        assertEquals("删除“OpenAI”？", t.lookup("Delete “OpenAI”?"))
        assertEquals("搜索模型", t.lookup("Search models"))
    }
}
