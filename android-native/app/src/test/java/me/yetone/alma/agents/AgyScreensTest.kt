package me.yetone.alma.agents

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

/** Real agy panes in desktop-native/internal/herdr/testdata/agy-screens (see
 *  its README), read as desktop reads them (prompt_agyscreens_test.go). */
class AgyScreensTest {
    private val dir: File = generateSequence(File("").absoluteFile) { it.parentFile }
        .map { File(it, "desktop-native/internal/herdr/testdata/agy-screens") }
        .first { it.isDirectory }

    private fun fixture(name: String) = File(dir, name).readText()

    /** X: @Orz_C, 2026-12-08: idle agy's answer ended in "1. … 2. …" and
     *  the phone showed the two items as choices to pick. */
    @Test
    fun idleAgyNumberedListIsNoQuestion() {
        for (name in listOf("report-2026-12-08-idle-list.txt", "idle-list.txt")) {
            val s = fixture(name)
            assertNull(name, PendingPrompt.parse(s))
            assertTrue(name, PendingPrompt.inputBoxShows(s))
            assertFalse(name, PendingPrompt.screenDialog(s))
            assertFalse(name, PendingPrompt.screenAsks(s))
        }
    }

    /** yetone, 2026-12-18: agy's quota dialog, a dim line under each
     *  choice, read as six choices, and the Chat view showed nothing. */
    @Test
    fun agyQuotaDialogFoldsDetails() {
        val s = fixture("quota-limit.txt")
        assertTrue(PendingPrompt.screenAsks(s))
        assertFalse(PendingPrompt.inputBoxShows(s))
        val p = PendingPrompt.parse(s)
        assertNotNull(p)
        assertEquals("Quota limit reached  (Google AI Ultra)", p!!.question)
        assertEquals(listOf("Add AI credits", "Switch model", "Not now"), p.options.map { it.label })
        assertEquals(
            listOf(
                "Purchase top-up credits in your browser",
                "Continue with another available model (/model)",
                "Wait until quota resets Dec 21 at 9:39 PM",
            ),
            p.options.map { it.detail },
        )
        assertEquals(0, p.cursor)
        assertTrue(p.cancel)
    }

    @Test
    fun agyApprovalAndQuestionStillRead() {
        val approval = fixture("approval.txt")
        val a = PendingPrompt.parse(approval)
        assertNotNull(a)
        assertEquals("Run this command?", a!!.question)
        assertEquals(
            listOf(
                "Yes, run command",
                "Yes, and always allow in this conversation for commands that start with 'date +%s > stamp.txt'",
                "Yes, and always allow for commands that start with 'date +%s > stamp.txt' (Persist to settings.json)",
                "No, cancel",
            ),
            a.options.map { it.label },
        )
        assertEquals(0, a.cursor)
        val question = fixture("question.txt")
        val q = PendingPrompt.parse(question)
        assertNotNull(q)
        assertEquals("Question 1/1: Do you prefer red or blue?", q!!.question)
        assertEquals(listOf("Red", "Blue", "Write-in..."), q.options.map { it.label })
        assertEquals(0, q.cursor)
        assertEquals(listOf(false, false, true), q.options.indices.map { q.isFreeText(it) })
        assertEquals(listOf(false, false, true), q.options.map { it.isWriteIn })
        assertFalse(q.options[2].writeInIsOpen)
        // Opened, the row says something else and still takes the words.
        val open = PendingPrompt.parse(question.replace("> 1. Red", "  1. Red").replace("  3. Write-in...", "> 3. Write-in reply..."))!!
        assertEquals(2, open.cursor)
        assertTrue(open.isFreeText(2))
        assertTrue(open.options[2].writeInIsOpen)
        assertTrue(open.options[2].hasNoWordsYet)
        assertFalse(PendingPrompt.inputBoxShows(approval))
        assertFalse(PendingPrompt.inputBoxShows(question))
    }

    /** X: @blankrezzz, 2026-12-13: agy 1.5.30 wraps a long choice back to
     *  the first column, or puts it all under its number (Chinese). The
     *  choices read their first row only, or the keys line as one more. */
    @Test
    fun agyWrappedChoicesReadWhole() {
        val w = PendingPrompt.parse(fixture("question-wrapped.txt"))!!
        assertEquals("Question 1/1: Which database would you like to use?", w.question)
        assertEquals(
            listOf(
                "(Recommended) PostgreSQL - A powerful, open-source object-relational database system known for reliability, feature robustness, and ACID compliance.",
                "SQLite - A lightweight, serverless, self-contained SQL database engine ideal for local storage, embedded apps, and small-to-medium workloads.",
                "MySQL - A widely used open-source relational database management system optimized for high-read web applications and broad ecosystem support.",
                "DuckDB - An in-process analytical SQL database management system designed for fast OLAP queries on structured data.",
                "Write-in...",
            ),
            w.options.map { it.label },
        )
        assertEquals(0, w.cursor)
        val cjk = fixture("question-cjk.txt")
        val c = PendingPrompt.parse(cjk)!!
        assertEquals("Question 1/1: 下一步先做哪件事？", c.question)
        assertEquals(
            listOf(
                "(Recommended) 梳理当前工作区与代码结构：先快速浏览项目目录、关键配置文件与最近提交记录，明确当前上下文与待办事项。",
                "编写或运行自动化测试：针对核心模块补充单元测试或集成测试，并在合适的测试环境上运行验证，确保现有功能稳定可靠。",
                "排查并修复已知问题或性能瓶颈：定位近期出现的报错、边界情况或性能退化点，量化基线后再进行针对性的修复与优化。",
                "整理文档与发布准备：更新接口说明、使用指南或变更日志，检查配置与依赖项是否完整，为后续交付或合并做好准备。",
                "Write-in...",
            ),
            c.options.map { it.label },
        )
        assertEquals(0, c.cursor)
        assertFalse(PendingPrompt.inputBoxShows(cjk))
    }

    /** Discord: BigXiaXia, 2026-12-10: agy's multiple choice ticks a box
     *  with Space; Enter answers the question, so a pick skipped it. */
    @Test
    fun agyMultipleChoiceTicksWithSpace() {
        val p = PendingPrompt.parse(fixture("multi-question.txt"))
        assertNotNull(p)
        assertEquals("Question 1/2: Which fruits do you like?", p!!.question)
        assertEquals(listOf("Apple", "Banana", "Cherry", "Write-in..."), p.options.map { it.label })
        assertEquals(listOf(false, false, false, null), p.options.map { it.checked })
        assertEquals(0, p.cursor)
        assertTrue(p.spaceToggles)
        assertEquals("space", p.toggleKey)
        assertTrue(p.submitsByEnter)
        assertEquals("↑/↓ Navigate · → Next · space Toggle · enter Submit · esc Skip", p.hints)
        val q = PendingPrompt.parse(fixture("question.txt"))!!
        assertFalse(q.spaceToggles)
        assertEquals("enter", q.toggleKey)
        assertFalse(q.submitsByEnter)
    }

    @Test
    fun listAboveInputBoxIsTranscript() {
        val rule = "─".repeat(40)
        // A message sent as a list sits under a rule with a ">" before it, like a cursor.
        assertNull(PendingPrompt.parse(listOf("> 1. fix the build", "  2. ship it", "", "● Done.", "", rule, "> ", rule, "? for shortcuts").joinToString("\n")))
    }

    @Test
    fun listWithTextUnderItWantsAMenusMarks() {
        assertNull(PendingPrompt.parse(listOf("Steps:", "1. Build", "2. Test", "", "Both pass on CI.", "› Write tests for @filename", "  ⏎ send").joinToString("\n")))
        assertEquals(2, PendingPrompt.parse(listOf("Pick one:", "1. Build", "2. Test").joinToString("\n"))?.options?.size)
        assertEquals(2, PendingPrompt.parse(listOf("Pick one:", "1. Build", "2. Test", "", "Note.", "Enter to select · Esc to cancel").joinToString("\n"))?.options?.size)
    }
    /** X: @_Orion0o, 2026-12-10: a subagent's call waits in agy's "┃"
     *  approval panel over its input box; the box read as no question up,
     *  and a message met herdr-core's "t13 is blocked (permission)". */
    @Test
    fun agySubagentApprovalPanelIsAQuestion() {
        val s = fixture("subagent-approval.txt")
        assertFalse(PendingPrompt.inputBoxShows(s))
        assertTrue(PendingPrompt.screenDialog(s))
        val p = PendingPrompt.parse(s)
        assertNotNull(p)
        assertEquals("self needs approval for Bash", p!!.question)
        assertEquals(listOf("Yes, approve", "No, deny"), p.options.map { it.label })
        assertNull(p.cursor)
        assertEquals("Bash", p.context?.title)
        assertEquals("touch s5.txt", p.context?.command)
        assertEquals(listOf(listOf("ctrl+k")), p.keys("1"))
        assertEquals(listOf(listOf("alt+j"), listOf("2"), listOf("esc")), p.keys("2"))

        // Without the subagents' list under the box, the same.
        val bare = s.replace("  ● Agent(self: S5 Shell Runner)  Blocked · Bash · 6s\n", "")
        assertFalse(PendingPrompt.inputBoxShows(bare))
        assertEquals("self needs approval for Bash", PendingPrompt.parse(bare)?.question)

        // A panel quoted in the transcript, the box not right under it, asks nothing.
        val quoted = listOf(
            " ┃ self needs approval for Bash",
            " ┃ ctrl+k approve · alt+j manage",
            "",
            "● It asked me to approve.",
            "─".repeat(40),
            ">",
            "─".repeat(40),
            "? for shortcuts",
        ).joinToString("\n")
        assertNull(PendingPrompt.parse(quoted))
        assertTrue(PendingPrompt.inputBoxShows(quoted))
    }

    @Test
    fun agyFilePermissionStillReads() {
        val s = fixture("file-permission.txt")
        val p = PendingPrompt.parse(s)
        assertNotNull(p)
        assertEquals("Allow creation of this file?", p!!.question)
        assertEquals(3, p.options.size)
        assertEquals(0, p.cursor)
        assertNull(p.keys("1"))
        assertFalse(PendingPrompt.inputBoxShows(s))
    }

    @Test
    fun hcBlockedRefusalIsKnown() {
        assertTrue(AgentError("t13 is blocked (permission)").agentBlocked)
        assertTrue(AgentError("whatever", code = "agent_blocked").agentBlocked)
        assertFalse(AgentError("pane not found").agentBlocked)
    }
}
