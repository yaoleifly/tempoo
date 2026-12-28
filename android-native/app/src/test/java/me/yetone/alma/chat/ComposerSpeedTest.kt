package me.yetone.alma.chat

import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Codex's Ultrafast (Discord: jimmy): `fastMode` with `metadata.ultrafast`. */
class ComposerSpeedTest {
    private fun thread(json: String) = ChatThread.from(JsonValue.parse(json))!!

    @Test fun aChatsOwnSpeed() {
        assertNull(thread("""{"id":"t"}""").speed)
        assertEquals(ComposerSpeed.Fast, thread("""{"id":"t","fastMode":true}""").speed)
        assertEquals(ComposerSpeed.Ultrafast, thread("""{"id":"t","fastMode":true,"metadata":{"ultrafast":true}}""").speed)
        // Fast switched off by a client that doesn't know the mark.
        assertEquals(ComposerSpeed.Standard, thread("""{"id":"t","fastMode":false,"metadata":{"ultrafast":true}}""").speed)
    }

    @Test fun choosingKeepsTheRestOfTheMetadata() {
        val t = thread("""{"id":"t","metadata":{"labelIds":["l1"]}}""").withSpeed(ComposerSpeed.Ultrafast)
        assertEquals(ComposerSpeed.Ultrafast, t.speed)
        assertEquals("l1", t.raw["metadata"]?.get("labelIds")?.get(0)?.string)
        // And through the copy kept on the phone.
        assertEquals(ComposerSpeed.Ultrafast, ChatThread.from(t.cacheJSON(keepPath = true))!!.speed)
        assertEquals(ComposerSpeed.Fast, t.withSpeed(ComposerSpeed.Fast).speed)
    }

    @Test fun oneUpdateCarriesBoth() {
        val f = ComposerSpeed.Ultrafast.fields
        assertEquals(true, f["fastMode"]?.bool)
        assertEquals(true, f["metadata"]?.get("ultrafast")?.bool)
        // Plain Fast says nothing of the mark: the server drops it.
        assertNull(ComposerSpeed.Fast.fields["metadata"])
        assertEquals(false, ComposerSpeed.Standard.fields["fastMode"]?.bool)
    }

    @Test fun onlyACodexModelThatOffersIt() {
        fun model(type: String, caps: String) =
            ModelInfo.from(JsonValue.parse("""{"providerId":"p","id":"m","providerType":"$type","capabilities":$caps}"""))!!
        assertTrue(model("acp", """{"acpFastMode":true,"acpUltrafast":true}""").ultrafast)
        assertFalse(model("acp", """{"acpFastMode":true}""").ultrafast)
        assertFalse(model("openai", """{"serviceTiers":["priority"],"acpUltrafast":true}""").ultrafast)
    }
}
