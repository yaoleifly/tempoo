package me.yetone.alma.agents

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

/** Lists drawn without numbers: pi's /model and its extensions' selects,
 *  Claude Code's own dialogs. The same cases as desktop-native's
 *  internal/herdr/prompt_pimodel_test.go and iOS's PendingPromptTests. */
class PendingPromptBareTest {
    private val dir: File = generateSequence(File("").absoluteFile) { it.parentFile }
        .map { File(it, "desktop-native/internal/herdr/testdata/pi-model-screens") }
        .first { it.isDirectory }

    private val summaryOverModels = """
  1. 桌面 v0.4.1707 已发布
  2. iOS 1.69 已上传
 Model: qoder/qmodel_38max
────────────────────────────────────────────────────────────────────

Only showing models from configured providers. Use /login to add
providers.

>

→ ✓ qoder/qmodel_38max (Qwen3.8-Max · Qoder) [magpie]
    auto/gemini-4-neon (Gemini 4 Neon · routing group) [magpie] ·
default
    claude-fable-5 [anthropic]
  ✓ claude-haiku-4-5 [anthropic]
  (1/762)

  Model Name: Qwen3.8-Max · Qoder

  Enter to select · Ctrl+S to set as default · Escape/Ctrl+C to
cancel
────────────────────────────────────────────────────────────────────
~/workspace/projects/alma (desktop-native-mygo)
""".trimStart('\n')

    @Test
    fun piModelUnderANumberedReply() {
        val p = PendingPrompt.parse(summaryOverModels)
        assertNotNull(p)
        p!!
        assertTrue(p.bare)
        assertTrue(p.cancel)
        assertEquals(0, p.cursor)
        assertEquals("Only showing models from configured providers. Use /login to add providers.", p.question)
        assertNull(p.context)
        assertEquals(
            listOf(
                "qoder/qmodel_38max (Qwen3.8-Max · Qoder) [magpie] ✓",
                "auto/gemini-4-neon (Gemini 4 Neon · routing group) [magpie] · default",
                "claude-fable-5 [anthropic]",
                "claude-haiku-4-5 [anthropic] ✓",
            ),
            p.options.map { it.label },
        )
        assertEquals(2, p.steps(p.row(2)))
        assertTrue(PendingPrompt.screenAsks(summaryOverModels))
    }

    /** omp 19.4.8's /switch sheet as tmux drew it (X: @Orz_C), the same
     *  cases as desktop-native's prompt_ompswitch_test.go. */
    @Test
    fun ompSwitchSheetCaptured() {
        val ompDir = File(dir.parentFile, "omp-switch-screens")
        val all = listOf(
            "anthropic/claude-haiku-5-5",
            "openai/gpt-5.6-sol",
            "anthropic/claude-opus-5-5 ✓",
            "anthropic/claude-sonnet-5-5",
            "anthropic/claude-fable-5-2",
            "anthropic/claude-mythos-5-2",
        )
        val query = listOf(
            "anthropic/claude-sonnet-5-5",
            "anthropic/claude-sonnet-5",
            "anthropic/claude-sonnet-4-6",
            "anthropic/claude-sonnet-4-5-20250929",
            "anthropic/claude-sonnet-4-5",
        )
        for ((name, cursor, want) in listOf(
            Triple("cursor-on-current.txt", 2, all),
            Triple("cursor-on-recent.txt", 0, all),
            Triple("narrow.txt", 0, all),
            Triple("query.txt", 0, query),
        )) {
            val screen = File(ompDir, name).readText()
            assertTrue(name, PendingPrompt.screenDialog(screen))
            assertTrue(name, PendingPrompt.screenAsks(screen))
            val p = PendingPrompt.parse(screen)
            assertNotNull(name, p)
            p!!
            assertTrue(name, p.bare)
            assertTrue(name, p.cancel)
            assertEquals(name, cursor, p.cursor)
            assertEquals(name, "Switch Model", p.question)
            assertEquals(name, want, p.options.map { it.label })
            // The rule between the recent models and the rest is no row to
            // omp's cursor: ↑/↓ go by the models alone.
            assertEquals(name, 3 - cursor, p.steps(p.row(3)))
        }
        // The sheet closed, its rows above the input box, is no question.
        val closed = File(ompDir, "query.txt").readText().trimEnd('\n').split("\n") + listOf("", "─────", " > ", "─────")
        assertNull(PendingPrompt.ompSwitchSheet(closed))
    }

    @Test
    fun piModelCaptured() {
        for ((name, cursor) in listOf("cursor-on-current.txt" to 0, "cursor-moved.txt" to 2)) {
            val screen = File(dir, name).readText()
            val p = PendingPrompt.parse(screen)
            assertNotNull(name, p)
            p!!
            assertTrue(name, p.bare)
            assertEquals(name, 10, p.options.size)
            assertEquals(name, cursor, p.cursor)
            assertEquals(name, "auto/gemini-4-neon (Gemini 4 Neon · routing group) [magpie] · default ✓", p.options[0].label)
            assertEquals(name, "claude-fable-5-1 [anthropic]", p.options[2].label)
            assertTrue(name, PendingPrompt.screenAsks(screen))
        }
    }

    @Test
    fun claudeDialogWithoutNumbers() {
        val screen = """
────────────────────────────────────────────────────────────────────
 Teach auto mode about your environment?

 ❯ Continue
   Not now

 Enter to continue · Esc to cancel
""".trimStart('\n')
        val p = PendingPrompt.parse(screen)
        assertNotNull(p)
        assertEquals("Teach auto mode about your environment?", p!!.question)
        assertEquals(listOf("Continue", "Not now"), p.options.map { it.label })
        assertEquals(0, p.cursor)
        assertTrue(p.bare)
        assertTrue(p.cancel)
    }

    @Test
    fun idleComposerAsksNothing() {
        // A numbered list in the reply, the input box under it, its footer
        // saying esc (agy's): no question.
        val screen = """
  1. Ship the fix
  2. Reply on Discord

────────────────────────────────────────────────────────────────────
> 
────────────────────────────────────────────────────────────────────
  esc to cancel
""".trimStart('\n')
        assertFalse(PendingPrompt.screenAsks(screen))
        // Words in brackets on a status line are no dialog's keys.
        assertFalse(PendingPrompt.screenDialog("⠋ Thinking... (Enter/Esc to cancel)\n"))
    }

    @Test
    fun agyWorkingSentMessageIsNoList() {
        // agy at work that herdr calls blocked (X: @Orz_C): the message sent
        // last over its input box and the lines after it are no list.
        val rule = "─".repeat(60)
        val talk = listOf(
            "> 测试12345， 忽略这条消息",
            "  ● [09:07:48] cron (28 */2 * * *) running",
            "  ● [09:07:48] cron (every 30 minutes) running",
            "",
            "⣿ Working...",
        )
        assertNull(PendingPrompt.parse((talk + listOf(rule, ">", rule, "esc to cancel     auto · Gemini 4 Neon")).joinToString("\n")))
        assertNull(PendingPrompt.parse((talk + listOf(rule, "> ", "$rule esc to cancel")).joinToString("\n")))
        val dialog = talk.take(3) + listOf(rule, " Allow this?", " → Yes", "   No", "", " enter select · esc cancel")
        assertEquals(2, PendingPrompt.parse(dialog.joinToString("\n"))?.options?.size)
    }

    @Test
    fun agyTaskPanelUnderInputBoxIsNoDialog() {
        // agy 1.5.25 with background tasks draws them in a panel between its
        // input box and the footer (X: @Orz_C, cron tasks running).
        val rule = "─".repeat(120)
        val screen = listOf(
            "> 测试12345，忽略这条消息",
            "  ● [09:07:48] cron (every 30 minutes) running",
            "⣿ Working...",
            rule, ">", rule,
            "  ● [22:47:17] sleep 40 running",
            "  ● [09:07:48] cron (every 30 minutes) running",
            rule,
            "esc to cancel                    auto · Gemini 4 Neon · high · 2 task(s) · /tasks",
        ).joinToString("\n")
        assertFalse(PendingPrompt.screenDialog(screen))
        assertNull(PendingPrompt.parse(screen))
        val dialog = listOf("⣿ Working...", rule, " Allow this?", " → Yes", "   No", rule, "  ● [22:47:17] sleep 40 running", rule, " enter select · esc cancel")
        assertTrue(PendingPrompt.screenDialog(dialog.joinToString("\n")))
    }

    @Test
    fun agySubagentsAndSwarmPanelUnderInputBoxIsNoDialog() {
        val rule = "─".repeat(100)
        val head = listOf(
            "─".repeat(60),
            "> 选A，但是你要调整一下。首先，整个场景的质感还是没有像那个原推中那个视频的质感。",
            "  一定的动感在的，比如说他抽完烟进入汽车，然后发动汽车把车开走。",
            "",
            "⣻ Calling MCP tool... 3s",
        )
        val subagents = (head + listOf(
            rule, ">", rule,
            "  ● Swarm(Cards)  coordinator: @desktop-ui … · 9 posts",
            "  ● Agent(worker: ui)  Running command · 1m06s",
            "  ↓ 1 more",
            rule,
            "esc to cancel                         accept-edits · Gemini Neon · xhigh · 2 subagents · /agents",
        )).joinToString("\n")
        assertTrue(PendingPrompt.inputBoxShows(subagents))
        assertFalse(PendingPrompt.screenDialog(subagents))
        assertNull(PendingPrompt.parse(subagents))

        // Defense-in-depth: even with an unfamiliar panel under the input box,
        // a wrapped user message above the input box is never a bare menu.
        val unknown = (head + listOf(
            rule, ">", rule,
            "  Some future status panel line",
            rule,
            "esc to cancel                         accept-edits · Gemini Neon · xhigh",
        )).joinToString("\n")
        assertNull(PendingPrompt.parse(unknown))

        // A real dialog over a subagent panel is still recognized.
        val dialog = listOf(
            "⣿ Working...", rule, " Allow this?", " → Yes", "   No",
            rule, "  ● Agent(self: Runner)  Working · 12s",
            rule, " enter select · esc cancel",
        ).joinToString("\n")
        assertFalse(PendingPrompt.inputBoxShows(dialog))
        assertTrue(PendingPrompt.screenDialog(dialog))
        assertEquals(2, PendingPrompt.parse(dialog)?.options?.size)
    }

    @Test
    fun ompApprovalCaptured() {
        val ompDir = File(dir.parentFile, "omp-approval-screens")
        val shot = File(ompDir, "bash-screenshot.txt").readText()
        assertTrue(PendingPrompt.screenDialog(shot))
        assertTrue(PendingPrompt.screenAsks(shot))
        assertFalse(PendingPrompt.inputBoxShows(shot))
        assertNull(PendingPrompt.dividerColumn(shot.split("\n")))
        val p = PendingPrompt.parse(shot)
        assertNotNull(p)
        p!!
        assertTrue(p.bare)
        assertTrue(p.cancel)
        assertEquals(0, p.cursor)
        assertEquals("Allow tool: bash", p.question)
        assertEquals(listOf("Approve", "Approve bash for this session", "Deny"), p.options.map { it.label })
        assertEquals("""git log -n 15 --oneline; echo "---"; ls -la""", p.context?.command)
        assertNull(p.context?.raw)
        assertEquals(listOf("enter"), AgentNotifications.notificationKeys(true, p, p))
        assertEquals(listOf("down", "down", "enter"), AgentNotifications.notificationKeys(false, p, p))

        val narrow = PendingPrompt.parse(File(ompDir, "narrow-bash.txt").readText())!!
        val whole = """git log -n 15 --oneline; echo "---"; ls -la --color=auto"""
        val bash = HerdrToolCall.from(JsonValue.parse("""{"id":"c1","name":"Bash","input":{"command":"git log -n 15 --oneline; echo \"---\"; ls -la --color=auto"}}""")!!)!!
        val aligned = narrow.aligned(listOf(bash))
        assertEquals(whole, aligned.context?.command)
        assertEquals(true, aligned.context?.fromCall)
        assertTrue(narrow.isSameSubject(aligned))

        val grants = PendingPrompt.parse(File(ompDir, "grants.txt").readText())!!
        assertEquals("Allow tool: write", grants.question)
        assertEquals(listOf("Remember across sessions", "Approve Directory: ~/src", "Approve File", "Approve Once", "Deny"), grants.options.map { it.label })
        assertEquals(false, grants.options[0].checked)
        assertEquals(3, grants.cursor)

        val strict = PendingPrompt.parse(File(ompDir, "strict.txt").readText())!!
        assertNull(strict.cursor)
        assertEquals(listOf(listOf("ctrl+q")), strict.keys("1"))
        assertEquals(listOf(listOf("esc")), strict.keys("2"))
        assertEquals("rm -rf /tmp/test-dir", strict.context?.command)
        assertEquals(listOf("Critical command pattern matched"), strict.context?.notes)
        assertEquals(listOf("ctrl+q"), AgentNotifications.notificationKeys(true, strict, strict))
        assertEquals(listOf("esc"), AgentNotifications.notificationKeys(false, strict, strict))

        val drafting = PendingPrompt.parse(File(ompDir, "drafting.txt").readText())!!
        assertNull(drafting.cursor)
        assertEquals(listOf(listOf("ctrl+q")), drafting.keys("1"))
        assertEquals(listOf(listOf("enter")), drafting.keys("2"))

        for (name in listOf("ascii.txt", "nerd.txt")) {
            val s = File(ompDir, name).readText()
            assertTrue(name, PendingPrompt.screenDialog(s))
            val parsed = PendingPrompt.parse(s)!!
            assertEquals(name, "Allow tool: bash", parsed.question)
            assertEquals(name, "ls -la", parsed.context?.command)
        }

        val scroll = PendingPrompt.parse(File(ompDir, "scrollbar.txt").readText())!!
        val raw = scroll.context?.raw!!
        assertFalse(raw.contains("█"))
        assertFalse(raw.contains("│"))
        assertTrue(raw.contains("Command:\n  ✓ step 1 (allowed: rule)"))
    }
}
