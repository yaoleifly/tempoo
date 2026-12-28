package me.yetone.alma.agents

import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** The agents list's search matches every word, in any field of the row. */
class AgentSearchTest {
    @Test fun everyWordAnywhereIgnoringCaseAndAccents() {
        val f = listOf("Fix the café login", "alma")
        assertTrue(AgentSearch.matches(AgentSearch.terms("  CAFE   alma "), f))
        assertTrue(AgentSearch.matches(AgentSearch.terms("login fix"), f))
        assertFalse(AgentSearch.matches(AgentSearch.terms("login herdr"), f))
        assertTrue(AgentSearch.matches(AgentSearch.terms("   "), f))
        assertTrue(AgentSearch.matches(AgentSearch.terms("修复"), listOf("修复登录")))
    }

    @Test fun filtersTabsByTitleWorkspaceAgentAndFolder() {
        val snap = HerdrSnapshot.from(
            JsonValue.of(
                "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w1", "label" to "alma"), JsonValue.of("workspace_id" to "w2", "label" to "herdr"))),
                "tabs" to JsonValue.Arr(
                    listOf(
                        JsonValue.of("tab_id" to "t1", "workspace_id" to "w1", "label" to "Search box"),
                        JsonValue.of("tab_id" to "t2", "workspace_id" to "w2", "label" to "Release notes"),
                    ),
                ),
                "panes" to JsonValue.Arr(
                    listOf(
                        JsonValue.of("pane_id" to "p1", "workspace_id" to "w1", "tab_id" to "t1", "agent" to "claude", "cwd" to "/Users/me/alma"),
                        JsonValue.of("pane_id" to "p2", "workspace_id" to "w2", "tab_id" to "t2", "agent" to "codex", "cwd" to "/Users/me/herdr/site"),
                    ),
                ),
            ),
        )
        fun ids(q: String) = AgentSearch.filter(snap, snap.tabs + snap.tabs, q).map { it.id }
        assertEquals(listOf("t1", "t2"), ids(""))
        assertEquals(listOf("t1"), ids("search"))
        assertEquals(listOf("t2"), ids("herdr"))
        assertEquals(listOf("t1"), ids("claude code"))
        assertEquals(listOf("t2"), ids("site notes"))
        assertEquals(emptyList<String>(), ids("nothing"))
    }

    @Test
    fun wordsKeptBetweenLettersFollowTheChat() {
        val words = AgentSearch.Words()
        val t = AgentSearch.terms("cafe")
        assertTrue(words.matches(t, "t1", listOf("Café", null)))
        assertTrue(words.matches(AgentSearch.terms("caf"), "t1", listOf("Café", null)))
        // Renamed while the search is open: found by the new name only.
        assertFalse(words.matches(t, "t1", listOf("Tea room", null)))
        assertTrue(words.matches(AgentSearch.terms("TEA"), "t1", listOf("Tea room", null)))
        // Two chats never answer for each other.
        assertFalse(words.matches(AgentSearch.terms("tea"), "t2", listOf("Café")))
        assertTrue(words.matches(emptyList(), "t3", listOf(null)))
    }

    @Test
    fun plainAndAccentedWordsFoldTheSame() {
        assertEquals("login fix #12", AgentSearch.fold("LOGIN Fix #12"))
        assertEquals("cafe creme", AgentSearch.fold("Café CRÈME"))
    }

    /** Whether a tab has a name of its own is mostly told by its first letter;
     *  it says what the whole pattern says (postmortem 707). */
    @Test
    fun aTabNamedByItsNumberHasNoName() {
        val generic = Regex("(?i)^(\\d+|tab \\d+)$")
        for (label in listOf("", " ", "3", " 12 ", "tab 3", "Tab 12", "TAB 7", " tab 4 ", "tab", "tab x", "tab  3", "table", "Tests", "3a", "a3", "第三个", "修复 3", "éa", "[x]", "@me", "zsh", "Fix the build")) {
            val tab = HerdrTab("t", "w", 9, label, AgentStatus.Idle)
            assertEquals(label, label.isNotBlank() && !generic.matches(label.trim()), tab.isNamed)
        }
    }
}
