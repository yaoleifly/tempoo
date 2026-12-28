package me.yetone.alma.agents

import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** Antigravity (agy) is in the new-tab menus, as on the computer and iOS
 *  (herdr.AgentKinds, AgentKind.agy): it opens on its chat, which the
 *  computer reads from the lock agy holds, and has no resume to restart. */
class AgyPaneTest {
    private fun pane(extra: String) =
        HerdrPane.from(JsonValue.parse("""{"pane_id":"w1:p1","workspace_id":"w1","tab_id":"w1:t1"$extra}""")!!)!!

    @Test fun newTabListsEveryAgentTheComputerStarts() {
        // desktop-native/internal/herdr/types.go AgentKinds, in its order.
        assertEquals(listOf("claude", "codex", "pi", "omp", "amp", "opencode", "devin", "hermes", "agy", "grok"), AgentKind.entries.map { it.raw })
        assertEquals(AgentKind.Agy, AgentKind.of("agy"))
        assertEquals("Antigravity", AgentKind.Agy.title)
    }

    /** Devin's CLI is named and marked like Amp: its terminal, no chat (X: @deyun_ma). */
    @Test fun devinIsKnownByName() {
        assertEquals(AgentKind.Devin, AgentKind.of("devin"))
        assertEquals("Devin", AgentKind.Devin.title)
        val devin = pane(""","agent":"devin"""")
        assertFalse(devin.opensInChat)
        assertEquals("Devin", devin.agentName)
    }

    /** Hermes is started from the new-tab menu and shown as its terminal (X: @0x0000001b). */
    @Test fun hermesIsKnownByName() {
        assertEquals(AgentKind.Hermes, AgentKind.of("hermes"))
        assertEquals("Hermes", AgentKind.Hermes.title)
        val hermes = pane(""","agent":"hermes"""")
        assertFalse(hermes.opensInChat)
        assertEquals("Hermes", hermes.agentName)
        assertEquals(listOf("--yolo"), AgentLaunchCatalog.applyPermissionMode("bypass", emptyList(), AgentKind.Hermes))
        assertEquals(emptyList<String>(), AgentLaunchCatalog.applyPermissionMode("ask", emptyList(), AgentKind.Hermes))
    }

    /** Grok Build is in the new-tab menu and opens as a chat, read from its chat_history.jsonl (Discord: KazeM). */
    @Test fun grokIsKnownByName() {
        assertEquals(AgentKind.Grok, AgentKind.of("grok"))
        assertEquals("Grok Build", AgentKind.Grok.title)
        val grok = pane(""","agent":"grok"""")
        assertTrue(grok.opensInChat)
        assertEquals("Grok", grok.agentName)
    }

    @Test fun agyOpensAsAChat() {
        assertTrue(pane(""","agent":"agy"""").opensInChat)
        val named = pane(""","agent":"agy","agent_session":{"agent":"agy","kind":"id","value":"7b4b53b1-0bb4-4391-b86e-680cea68e587"}""")
        assertTrue(named.hasChat)
        assertTrue(named.canRestart)
        assertFalse(pane(""","agent":"agy"""").canRestart)
        assertEquals("Antigravity", named.agentName)
        assertTrue(named.commandShowsOnScreen("/model"))
    }
}
