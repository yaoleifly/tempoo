package me.yetone.alma.agents

import me.yetone.alma.chat.PromptInfo
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/** The composer's "/" list, as on iOS. */
class AgentCommandTest {
    @Test fun slashQueryWhileTheNameIsTyped() {
        assertEquals("", AgentCommand.slashQuery("/"))
        assertEquals("com", AgentCommand.slashQuery("/com"))
        assertNull(AgentCommand.slashQuery("/compact now"))
        assertNull(AgentCommand.slashQuery("hi"))
    }

    @Test fun startsBeforeContains() {
        val all = listOf("review", "skill:view", "compact", "vibe").map { AgentCommand(it, "") }
        assertEquals(listOf("vibe", "review", "skill:view"), AgentCommand.matching("vi", all).map { it.name })
        assertEquals(all, AgentCommand.matching("", all))
    }

    /** One name, a command and a prompt: the "/" list has both. */
    @Test fun commandsAndPromptsAreBothListed() {
        val commands = AgentCommand.matching("rev", listOf(AgentCommand("compact", ""), AgentCommand("review", "")))
        assertEquals(listOf("review"), commands.map { it.name })
        val all = listOf(
            PromptInfo("1", "ship", "commit, then review it"),
            PromptInfo("2", "Review", "review {{file}}"),
            PromptInfo("3", "tidy", "clean up"),
        )
        // By name, then by what it says.
        assertEquals(listOf("2", "1"), PromptInfo.matching("rev", all).map { it.id })
        assertEquals(all, PromptInfo.matching("", all))
    }

    @Test fun builtInsAreTheAgents() {
        assertEquals("clear", AgentCommand.builtIn("claude")[1].name)
        assertEquals("new", AgentCommand.builtIn("codex")[1].name)
        val omp = AgentCommand.builtIn("omp").map { it.name }
        assertEquals(listOf("model", "switch", "new", "clear", "compact"), omp.take(5))
        assertEquals("quit", omp.last())
        assertEquals(true, "tree" in omp) // answered on the pane's screen since 199396701
        val pi = AgentCommand.builtIn("pi").map { it.name }
        assertEquals(listOf("model", "thinking", "new"), pi.take(3))
        assertEquals("quit", pi.last())
        assertEquals(false, "tree" in pi)
        assertEquals(emptyList<AgentCommand>(), AgentCommand.builtIn("agy"))
    }

    @Test fun inChineseWhenThePhoneIs() {
        val was = java.util.Locale.getDefault()
        try {
            java.util.Locale.setDefault(java.util.Locale.SIMPLIFIED_CHINESE)
            assertEquals("选择模型", AgentCommand.builtIn("claude").first { it.name == "model" }.description)
            assertEquals("退出 omp", AgentCommand.builtIn("omp").last().description)
            java.util.Locale.setDefault(java.util.Locale.US)
            assertEquals("Quit omp", AgentCommand.builtIn("omp").last().description)
        } finally {
            java.util.Locale.setDefault(was)
        }
    }

    // X (@Michael25651150): "@" in a Claude Code chat lists its subagents,
    // "$" in a codex chat its skills. As on iOS.
    @Test fun mentionSigilPerAgent() {
        assertEquals('@', AgentCommand.mentionSigil("claude"))
        assertEquals('$', AgentCommand.mentionSigil("codex"))
        assertNull(AgentCommand.mentionSigil("pi"))
        assertNull(AgentCommand.mentionSigil(null))
    }

    @Test fun mentionQueryAtTheEnd() {
        assertEquals("code" to 4, AgentCommand.mentionQuery("ask @code", '@'))
        assertEquals("" to 0, AgentCommand.mentionQuery("@", '@'))
        assertEquals("agent-tools:te" to 0, AgentCommand.mentionQuery("@agent-tools:te", '@'))
        assertEquals("rev" to 4, AgentCommand.mentionQuery("use \$rev", '$'))
        assertNull(AgentCommand.mentionQuery("mail me@example", '@'))
        assertNull(AgentCommand.mentionQuery("@code-reviewer look", '@'))
        assertNull(AgentCommand.mentionQuery("@x", '$'))
        assertNull(AgentCommand.mentionQuery("@读", '@'))
    }

    @Test fun mentionsMatchByName() {
        val all = listOf(AgentCommand("code-reviewer", "Reviews code"), AgentCommand("tools:tester", "Writes tests for the code"), AgentCommand("Explore", "Explores a codebase"))
        assertEquals(listOf("tools:tester"), AgentCommand.matchingMentions("te", all, '@').map { it.name })
        assertEquals(listOf("Explore"), AgentCommand.matchingMentions("agent-exp", all, '@').map { it.name })
        assertEquals(listOf("code-reviewer"), AgentCommand.matchingMentions("code", all, '@').map { it.name })
        assertEquals("@agent-tools:tester", AgentCommand.mentionText("tools:tester", '@'))
        assertEquals("\$deploy", AgentCommand.mentionText("deploy", '$'))
        val colonAgents = listOf(AgentCommand("mytest-agent", "Mid match"), AgentCommand("tools:tester", "Segment prefix"))
        assertEquals(listOf("tools:tester", "mytest-agent"), AgentCommand.matchingMentions("test", colonAgents, '@').map { it.name })
    }
}
