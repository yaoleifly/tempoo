package me.yetone.alma.chat

import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import org.junit.Assert.*
import org.junit.Test
import java.io.File

class RetryStatusTest {
    private fun zhTranslate(): (String) -> String {
        val t = L10n.Table()
        val f = File("src/main/assets/l10n/zh-Hans.strings")
        if (f.exists()) t.load(f.readText(Charsets.UTF_8))
        return { text -> t.lookup(text) ?: text }
    }

    @Test fun parseAndFormatCountdownAndInFlight() {
        val now = 1_800_000_000_000L
        val data = JsonValue.parse("""{"threadId":"t1","attempt":2,"maxAttempts":3,"statusCode":500,"message":"Internal Server Error","retryInMs":3000}""")!!
        val parsed = RetryStatus.parse(data, now) as RetryStatus.Parsed.Set
        val status = parsed.status
        assertEquals(2, status.attempt)
        assertEquals(3, status.maxAttempts)
        assertEquals(500, status.statusCode)
        assertEquals(3, status.remainingSeconds(now))

        val id = { s: String -> s }
        assertEquals("Upstream error (500) · retrying in 3s (2/3)…", status.formattedLabel(now, id))
        assertEquals("Upstream error (500) · retrying in 1s (2/3)…", status.formattedLabel(now + 2100L, id))
        assertEquals("Upstream error (500) · retrying (2/3)…", status.formattedLabel(now + 3000L, id))

        val zh = zhTranslate()
        assertEquals("上游返回 500，3 秒后重试（第 2/3 次）…", status.formattedLabel(now, zh))
        assertEquals("上游返回 500，正在第 2/3 次重试…", status.formattedLabel(now + 3000L, zh))
    }

    @Test fun parseHTTP499WithDetailNetworkErrorAndClear() {
        val now = 1_800_000_000_000L
        val id = { s: String -> s }
        val zh = zhTranslate()

        val d499 = JsonValue.parse("""{"threadId":"t1","attempt":2,"maxAttempts":3,"statusCode":499,"message":"upstream gateway closed","retryInMs":2000}""")!!
        val s499 = (RetryStatus.parse(d499, now) as RetryStatus.Parsed.Set).status
        assertEquals("Upstream error (499) · retrying in 2s (2/3)… · upstream gateway closed", s499.formattedLabel(now, id))
        assertEquals("上游返回 499，2 秒后重试（第 2/3 次）… · upstream gateway closed", s499.formattedLabel(now, zh))

        val dNet = JsonValue.parse("""{"threadId":"t1","attempt":3,"maxAttempts":6,"message":"Connection reset","retryInMs":4000}""")!!
        val sNet = (RetryStatus.parse(dNet, now) as RetryStatus.Parsed.Set).status
        assertEquals("Connection reset · retrying in 4s (3/6)…", sNet.formattedLabel(now, id))
        assertEquals("Connection reset，4 秒后重试（第 3/6 次）…", sNet.formattedLabel(now, zh))

        val dClear = JsonValue.parse("""{"threadId":"t1","clear":true}""")!!
        assertEquals(RetryStatus.Parsed.Clear, RetryStatus.parse(dClear, now))
    }

    @Test fun switchingToAnotherModel() {
        val id = { s: String -> s }
        fun status(json: String) = (RetryStatus.parse(JsonValue.parse(json)!!) as RetryStatus.Parsed.Set).status
        val limit = status("""{"attempt":1,"maxAttempts":1,"statusCode":429,"message":"You exceeded your quota","model":"p1:gpt-5.2:high"}""")
        assertEquals("You exceeded your quota · switching to gpt-5.2:high…", limit.formattedLabel(translate = id))
        assertEquals("You exceeded your quota，换用 gpt-5.2:high…", limit.formattedLabel(translate = zhTranslate()))
        val bare = status("""{"attempt":1,"maxAttempts":1,"statusCode":503,"message":"Service Unavailable","model":"p1:m"}""")
        assertEquals("HTTP 503 · switching to m…", bare.formattedLabel(translate = id))
        val none = status("""{"attempt":1,"maxAttempts":1,"model":"p1:m"}""")
        assertEquals("Upstream error · switching to m…", none.formattedLabel(translate = id))
        val plain = status("""{"attempt":1,"maxAttempts":3,"model":""}""")
        assertNull(plain.model)
        assertTrue(none.staysWhenStarting("p1:m"))
        assertFalse(none.staysWhenStarting("p1:other"))
        assertFalse(none.staysWhenStarting(null))
        assertFalse(plain.staysWhenStarting(null))
    }

    @Test fun outputDetectionClearsOnlyRealAssistantOutput() {
        assertFalse(RetryStatus.hasOutputToClear(emptyList()))
        assertFalse(RetryStatus.hasOutputToClear(listOf(Part(kind = PartKind.Text, text = "   "))))
        assertTrue(RetryStatus.hasOutputToClear(listOf(Part(kind = PartKind.Text, text = "hello"))))
        assertTrue(RetryStatus.hasOutputToClear(listOf(Part(kind = PartKind.Reasoning, text = "step"))))
        assertTrue(RetryStatus.hasOutputToClear(listOf(Part(kind = PartKind.Tool, toolName = "Bash"))))
    }
}
