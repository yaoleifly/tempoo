package me.yetone.alma.agents

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import me.yetone.alma.chat.FieldSelection
import me.yetone.alma.chat.PromptInfo
import me.yetone.alma.design.NavPath
import me.yetone.alma.design.SidebarPath
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayError
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

/** A new tab in a workspace whose worktree is on opens its page at once:
 *  chat-capable agents wait lazily until the first message is sent and stream
 *  worktree + agent launch steps inline, while bare terminals start right away.
 *  Mirrors desktop's TestE2EHdWorktree and iOS's WorktreeCreationsTests. */
class AgentPendingTabTest {
    private val now = CoroutineScope(Dispatchers.Unconfined)

    @After
    fun tearDown() {
        PendingTabs.clear()
        AgentsModel.startRetryMs = 500L
        AgentsModel.promptSettleMs = 30_000L
        AgentsModel.promptRetryMs = 500L
    }

    /** Fake Mac backend for tab.create / agent.start / agent.prompt RPCs. */
    private class Mac : Backend {
        var mode = "ok"
        var onTabCreate: ((progressID: String?) -> Unit)? = null
        var startCalls = 0
        var promptCalls = 0
        val rpcs = mutableListOf<JsonValue>()
        override val displayName = "fake"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            val json = body?.let { JsonValue.parse(it) } ?: JsonValue.Null
            if (path != "/api/herdr/rpc") return HttpResponse(404, emptyMap(), ByteArray(0))
            rpcs += json
            val rpcMethod = json["method"]?.string
            val params = json["params"]
            val out = when (rpcMethod) {
                "tab.create" -> {
                    val progress = params?.get("worktree")?.get("progress")?.string
                    onTabCreate?.invoke(progress)
                    if (mode == "tab_fail") {
                        JsonValue.of("error" to JsonValue.of("code" to "worktree_failed", "message" to "branch exists"))
                    } else {
                        JsonValue.of("result" to JsonValue.of("tab" to JsonValue.of("tab_id" to "t9"), "root_pane" to JsonValue.of("pane_id" to "p9")))
                    }
                }
                "agent.start" -> {
                    startCalls++
                    if (mode == "ok" && startCalls == 1) {
                        JsonValue.of("error" to JsonValue.of("code" to "invalid_state", "message" to "pane p9 is not an available shell"))
                    } else {
                        JsonValue.of("result" to JsonValue.of())
                    }
                }
                "agent.prompt" -> {
                    promptCalls++
                    when {
                        mode == "blocked" -> JsonValue.of("error" to JsonValue.of("code" to "agent_blocked", "message" to "trust this folder?"))
                        mode == "ok" && promptCalls == 1 -> JsonValue.of("error" to JsonValue.of("code" to "agent_not_ready", "message" to "warming up"))
                        mode == "ok" && promptCalls == 2 -> JsonValue.of("error" to JsonValue.of("code" to "unavailable", "message" to "terminal is still starting"))
                        else -> JsonValue.of("result" to JsonValue.of())
                    }
                }
                else -> JsonValue.of("result" to JsonValue.of())
            }
            return HttpResponse(200, emptyMap(), out.encoded())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
            throw RelayError.NotConnected()
        override suspend fun socket(path: String): BackendSocket = throw RelayError.NotConnected()
        override suspend fun shutdown() {}
    }

    private val snap = HerdrSnapshot.from(
        JsonValue.parse(
            """{"workspaces":[{"workspace_id":"w1","label":"app","tab_count":1,"git_repo":true,"worktree_setting":{"on":true,"base":"develop"}}],
            "tabs":[{"tab_id":"t9","workspace_id":"w1","label":"9"}],
            "panes":[{"pane_id":"p9","workspace_id":"w1","tab_id":"t9"}]}""",
        )!!,
    )

    @Test fun openWithoutWorktreeLeavesTheWorktreeOut() = runBlocking {
        val mac = Mac()
        val m = AgentsModel(mac, CoroutineScope(Dispatchers.Unconfined)).apply { devShow(snap, live = false) }
        val ws = snap.workspace("w1")!!
        assertEquals("p9", m.newAgentTab(ws, "/r/app", agent = null))
        assertEquals("p9", m.newAgentTab(ws, "/r/app", agent = null, worktree = false))
        assertEquals(true, mac.rpcs[0]["params"]?.get("worktree")?.bool)
        assertNull(mac.rpcs[1]["params"]?.get("worktree"))
    }

    @Test fun newAgentTabAndPromptStreamsStepsRetriesAndHandlesErrors() = runBlocking {
        AgentsModel.startRetryMs = 5L
        AgentsModel.promptRetryMs = 5L
        AgentsModel.promptSettleMs = 200L
        val mac = Mac()
        val m = AgentsModel(mac, CoroutineScope(Dispatchers.Unconfined)).apply { devShow(snap, live = false) }
        val ws = snap.workspace("w1")!!
        mac.onTabCreate = { id ->
            assertTrue(id != null && id.startsWith("wt-"))
            m.apply(JsonValue.of("type" to "worktree_progress", "id" to "other", "step" to "repo", "detail" to "ignored"))
            m.apply(JsonValue.of("type" to "worktree_progress", "id" to id, "step" to "fetch", "detail" to "origin"))
            m.apply(JsonValue.of("type" to "worktree_progress", "id" to id, "step" to "open", "detail" to "calm-fox"))
        }
        val heard = mutableListOf<WorktreeStep>()
        val created = m.newAgentTabAndPrompt(ws, "/r/app", AgentKind.Claude, worktree = true, prompt = "Fix the build") { heard += it }
        assertEquals(CreatedTab("p9", null), created)
        assertEquals(
            listOf(
                WorktreeStep("fetch", "origin"),
                WorktreeStep("open", "calm-fox"),
                WorktreeStep("agent", "Claude"),
                WorktreeStep("send", ""),
            ),
            heard,
        )
        assertEquals(2, mac.startCalls)
        assertEquals(3, mac.promptCalls)
        val startedName = mac.rpcs.last { it["method"]?.string == "agent.start" }["params"]?.get("name")?.string
        val promptParams = mac.rpcs.last { it["method"]?.string == "agent.prompt" }["params"]
        assertTrue(startedName != null && startedName.startsWith("claude-"))
        assertEquals(startedName, promptParams?.get("target")?.string)
        assertEquals("Fix the build", promptParams?.get("text")?.string)
        assertEquals(listOf("Fix the build"), m.chatModel("p9").sending.map { it.text })

        // Post-tab.create failure keeps the pane id and records startFailures instead of retrying tab.create.
        mac.mode = "blocked"
        mac.onTabCreate = null
        val blocked = m.newAgentTabAndPrompt(ws, "/r/app", AgentKind.Claude, worktree = true, prompt = "Hello")
        assertEquals(CreatedTab("p9", "trust this folder?"), blocked)
        assertEquals("trust this folder?", m.startFailures["p9"])

        // Without worktree emits open before agent and send.
        mac.mode = "plain"
        heard.clear()
        val plain = m.newAgentTabAndPrompt(ws, "/r/app", AgentKind.Claude, worktree = false, prompt = "Hi") { heard += it }
        assertEquals(CreatedTab("p9", null), plain)
        assertEquals(listOf(WorktreeStep("open", ""), WorktreeStep("agent", "Claude"), WorktreeStep("send", "")), heard)
        assertNull(mac.rpcs.last { it["method"]?.string == "tab.create" }["params"]?.get("worktree"))

        // Worktree failure throws before agent.start is invoked.
        mac.mode = "tab_fail"
        val startsBefore = mac.startCalls
        val err = runCatching { m.newAgentTabAndPrompt(ws, "/r/app", AgentKind.Claude, worktree = true, prompt = "Hi") }.exceptionOrNull()
        assertTrue(err is AgentError && err.message == "branch exists")
        assertEquals(startsBefore, mac.startCalls)
    }

    /** The blank of a prompt picked while the chat is made, handed on with it. */
    private fun handedBlank(change: PendingTab.() -> Unit): FieldSelection? {
        var handed: FieldSelection? = null
        val gate = CompletableDeferred<CreatedTab?>()
        val t = PendingTabs.begin("app", "", nav = null, lazy = true, onFollowUpDraft = { _, _, blank -> handed = blank }) { _, _, _ -> gate.await() }
        t.shown = 1
        t.submit(now, "First")
        t.pickPrompt(PromptInfo("1", "Review", " Review {{file}} "))
        t.selected = t.blankSelection!!.range
        t.change()
        gate.complete(CreatedTab("p9"))
        return handed
    }

    @Test fun theSelectedBlankGoesWithTheFollowUp() {
        val blank = handedBlank { attachments += ComposerAttachment(null, "a").apply { path = "/tmp/a b.png" } }!!
        assertEquals("\"/tmp/a b.png\" Review {{file}}", blank.text)
        assertEquals("{{file}}", blank.text.substring(blank.range.start, blank.range.end))
        assertNull("typed over", handedBlank { draft = " Review a.kt " })
        assertNull("the cursor is elsewhere", handedBlank { selected = null })
        assertNull("the page was left", handedBlank { shown = 0 })
    }

    @Test fun lazyTabWaitsForFirstMessageStreamsStepsAndPreservesFollowUpDraft() {
        val gate = CompletableDeferred<CreatedTab?>()
        val nav = NavPath(listOf(AgentRoute.HOME))
        val calls = mutableListOf<Pair<Boolean, String?>>()
        var followUp: Pair<String, String>? = null
        var emit: ((WorktreeStep) -> Unit)? = null
        val t = PendingTabs.begin(
            title = "app",
            base = "develop",
            nav = nav,
            agentName = "Claude",
            lazy = true,
            onFollowUpDraft = { pane, text, _ -> followUp = pane to text },
        ) { wt, prompt, onStep ->
            calls += wt to prompt
            emit = onStep
            gate.await()
        }
        nav.push(t.route)
        t.shown = 1
        assertFalse(t.busy)
        assertTrue(calls.isEmpty())
        assertFalse(t.submit(now, "   "))

        t.draft = "Fix flaky test"
        assertTrue(t.submit(now))
        assertTrue(t.busy)
        assertEquals("Fix flaky test", t.pendingPrompt)
        assertEquals("", t.draft)
        assertEquals(listOf(true to "Fix flaky test"), calls)

        emit?.invoke(WorktreeStep("repo", "alma"))
        emit?.invoke(WorktreeStep("fetch", "origin"))
        assertEquals(listOf("repo", "fetch"), t.steps.map { it.step.step })

        t.draft = "Also check CI"
        gate.complete(CreatedTab("p9"))
        assertEquals(AgentRoute.pane("p9"), t.pane)
        assertEquals("p9" to "Also check CI", followUp)
        assertEquals(listOf(AgentRoute.HOME, AgentRoute.pane("p9")), nav.ids)
        assertTrue(AgentKind.Claude.hasChat)
        assertFalse(AgentKind.Amp.hasChat)
    }

    @Test fun aSecondFirstMessageIsAnotherBubbleAndARetryIsNot() {
        var fail = true
        val nav = NavPath(listOf(AgentRoute.HOME))
        val gate = CompletableDeferred<CreatedTab?>()
        val t = PendingTabs.begin("app", "", nav, agentName = "Claude", lazy = true) { _, _, _ ->
            if (fail) throw AgentError("no") else gate.await()
        }
        nav.push(t.route)
        t.shown = 1
        assertFalse(t.starting)
        t.submit(now, "One")
        val one = t.first!!
        assertEquals("One", one.text)
        // It failed: what the agent starts on can be changed again.
        assertFalse(t.starting)
        val tried = t.lastTry
        assertEquals("no", tried.failed)
        t.submit(now, "Two")
        val two = t.first!!
        assertTrue(one.key != two.key)
        assertTrue(t.lastTry.number > tried.number)
        fail = false
        t.run(now)
        assertEquals(two, t.first)
        assertTrue(t.starting)
        gate.complete(CreatedTab("p9"))
    }

    @Test fun theCursorIsGivenToTheChatOnceAndToNoOther() {
        ComposerFocus.give("p9")
        assertFalse(ComposerFocus.take("p8"))
        assertTrue(ComposerFocus.take("p9"))
        assertFalse(ComposerFocus.take("p9"))
        // Only what was being typed in passes it on.
        for (typing in listOf(true, false)) {
            val nav = NavPath(listOf(AgentRoute.HOME))
            val t = PendingTabs.begin("app", "", nav) { _, _, _ -> CreatedTab("p7") }
            t.typing = { typing }
            nav.push(t.route)
            t.shown = 1
            t.run(now)
            assertEquals(typing, ComposerFocus.take("p7"))
        }
    }

    @Test fun theTabTakesThePendingPagesPlace() {
        val gate = CompletableDeferred<CreatedTab?>()
        val nav = NavPath(listOf(AgentRoute.HOME))
        val asked = mutableListOf<Boolean>()
        val t = PendingTabs.begin("app", " develop ", nav) { wt, _, _ -> asked += wt; gate.await() }
        assertEquals("develop", t.base)
        nav.push(t.route)
        t.shown = 1
        t.run(now)
        assertTrue(t.busy)
        assertNull(t.pane)
        assertEquals(listOf(AgentRoute.HOME, t.route), nav.ids)

        gate.complete(CreatedTab("p9"))
        assertEquals(AgentRoute.pane("p9"), t.pane)
        assertEquals(listOf(AgentRoute.HOME, AgentRoute.pane("p9")), nav.ids)
        // In place, not pushed: no slide, and Back goes to the list.
        assertTrue(nav.cut)
        // And the page that goes is drawn on under it, until it is all there.
        val over = nav.handOver!!
        assertEquals(t.route to AgentRoute.pane("p9"), over.from to over.to)
        assertTrue(t.swapped)
        assertEquals(listOf(true), asked)
    }

    /** The computer may have a base branch of its own for a blank one, so the
     *  page does not call it the default branch. */
    @Test fun aBlankBaseIsTheBaseBranchInBothLanguages() {
        val t = PendingTabs.begin("app", "", NavPath(listOf(AgentRoute.HOME))) { _, _, _ -> null }
        assertEquals("From the base branch", fromText(t))
        assertEquals("A fresh worktree from the base branch will be created when you send your first message.", readyDetail(t))
        val zh = L10n.Table().apply {
            for (f in listOf("zh-Hans.strings", "zh-Hans.android.strings")) load(File("src/main/assets/l10n/$f").readText())
        }
        assertEquals("基于基础分支", zh.lookup(fromText(t)))
        assertEquals("发送第一条消息时，将基于基础分支创建新的 Worktree。", zh.lookup(readyDetail(t)))
    }

    @Test fun aFailureKeepsStepsAndClearsThemOnRetryOrWithoutWorktree() {
        var fail: String? = "fatal: invalid reference: develop"
        val nav = NavPath(listOf(AgentRoute.HOME))
        val asked = mutableListOf<Pair<Boolean, String?>>()
        val t = PendingTabs.begin("app", "develop", nav, agentName = "Claude", lazy = true) { wt, prompt, onStep ->
            asked += wt to prompt
            if (fail != null) {
                onStep(WorktreeStep("repo", "alma"))
                throw AgentError(fail!!)
            }
            CreatedTab("p9")
        }
        nav.push(t.route)
        t.shown = 1
        t.submit(now, "Ship it")
        assertEquals("fatal: invalid reference: develop", t.failed)
        assertEquals(listOf("repo"), t.steps.map { it.step.step })
        assertFalse(t.busy)
        assertEquals(t, PendingTabs[t.id])
        assertNull(PendingTabs.lost)

        fail = null
        t.run(now, worktree = false)
        assertNull(t.failed)
        assertTrue(t.steps.isEmpty())
        assertEquals(listOf(true to "Ship it", false to "Ship it"), asked)
        assertEquals(listOf(AgentRoute.HOME, AgentRoute.pane("p9")), nav.ids)
    }

    @Test fun thePageLogsTheStepsOfThisTryOnly() {
        val gate = CompletableDeferred<CreatedTab?>()
        var tell: ((WorktreeStep) -> Unit)? = null
        val nav = NavPath(listOf(AgentRoute.HOME))
        val t = PendingTabs.begin("app", "", nav) { _, _, onStep -> tell = onStep; gate.await() }
        nav.push(t.route)
        t.shown = 1
        t.run(now)
        tell!!(WorktreeStep("repo", "app"))
        tell!!(WorktreeStep("someday", "x")) // a step this app doesn't know
        tell!!(WorktreeStep("fetch", "origin"))
        assertEquals(listOf("repo", "fetch"), t.log.map { it.step })
        repeat(20) { tell!!(WorktreeStep("dir", "~/x$it")) }
        assertEquals("kept to a dozen", 12, t.log.size)

        gate.completeExceptionally(AgentError("fatal: no remote"))
        tell!!(WorktreeStep("open", "late"))
        assertEquals("nothing after the try", 12, t.log.size)
        t.run(now, worktree = false)
        assertTrue("a new try starts a new log", t.log.isEmpty())
    }

    @Test fun aPageLeftDoesNotSwapAndAFailureGoesToTheList() {
        val gate = CompletableDeferred<CreatedTab?>()
        val nav = NavPath(listOf(AgentRoute.HOME))
        val t = PendingTabs.begin("app", "", nav) { _, _, _ -> gate.await() }
        assertEquals("", t.base)
        nav.push(t.route)
        t.shown = 1
        t.run(now)
        nav.pop()
        t.shown = 0
        PendingTabs.left(t)
        assertEquals(t, PendingTabs[t.id]) // still at it

        gate.completeExceptionally(AgentError("no space left on device"))
        assertEquals(listOf(AgentRoute.HOME), nav.ids)
        assertNull(PendingTabs[t.id])
        assertEquals("no space left on device", PendingTabs.lost)

        // Succeeding after Back: the tab is simply in the list.
        val g2 = CompletableDeferred<CreatedTab?>()
        val t2 = PendingTabs.begin("app", "", nav) { _, _, _ -> g2.await() }
        nav.push(t2.route)
        t2.run(now)
        nav.pop()
        t2.shown = 0
        PendingTabs.left(t2)
        g2.complete(CreatedTab("p9"))
        assertEquals(listOf(AgentRoute.HOME), nav.ids)
        assertNull(PendingTabs[t2.id])
    }

    @Test fun besideTheListTheTabOpensBesideIt() {
        val root = NavPath(emptyList())
        val list = SidebarPath(root, listOf(AgentRoute.HOME)) {}
        val t = PendingTabs.begin("app", "", list) { _, _, _ -> CreatedTab("p9") }
        list.push(t.route)
        assertEquals(t.route, list.shown)
        t.run(now)
        assertEquals(listOf(AgentRoute.HOME, AgentRoute.pane("p9")), root.ids)
        assertEquals(t.route to AgentRoute.pane("p9"), root.handOver?.let { it.from to it.to })
        assertFalse(swapPage(list, t.route, AgentRoute.pane("p8")))
        assertTrue(AgentRoute.isAgentPage(t.route))
    }

    @Test fun lazyAttachmentsGateSendQuotePathsAndReportUploadFailure() = runBlocking {
        val uploadGate = CompletableDeferred<String>()
        val nav = NavPath(listOf(AgentRoute.HOME))
        val sent = mutableListOf<Pair<Boolean, String?>>()
        val t = PendingTabs.begin(
            title = "app",
            base = "",
            nav = nav,
            agentName = "Claude",
            lazy = true,
            uploadData = { _, _, name ->
                if (name == "bad.bin") throw AgentError("too large")
                uploadGate.await()
            },
        ) { wt, prompt, _ ->
            sent += wt to prompt
            CreatedTab("p20")
        }
        nav.push(t.route)
        t.shown = 1
        assertTrue(t.canUpload)

        val job = kotlinx.coroutines.CoroutineScope(Dispatchers.Unconfined).launch {
            t.uploadBytes(null, byteArrayOf(1, 2, 3), "application/pdf", "my spec.pdf")
        }
        assertEquals(1, t.attachments.size)
        assertFalse(t.canSend)
        assertFalse(t.submit(now, "Review this"))

        uploadGate.complete("/tmp/my spec.pdf")
        job.join()
        assertTrue(t.canSend)

        t.uploadBytes(null, byteArrayOf(4), "application/octet-stream", "bad.bin")
        assertEquals(1, t.attachments.size)
        assertEquals("too large", t.uploadError)

        assertTrue(t.submit(now, "Review this"))
        assertEquals(listOf(true to "\"/tmp/my spec.pdf\" Review this"), sent)
        assertEquals("Review this", t.first?.text)
        assertEquals(listOf("my spec.pdf"), t.first?.fileNames)
        assertTrue(t.attachments.isEmpty())
        assertNull(t.uploadError)
        assertEquals(listOf(AgentRoute.HOME, AgentRoute.pane("p20")), nav.ids)
    }

    /** Each done step of the card's timeline says how long it took. */
    @Test
    fun stepDurations() {
        assertEquals("0.3s", wtStepDuration(340))
        assertEquals("12.3s", wtStepDuration(12_345))
        assertEquals("1m 15s", wtStepDuration(75_000))
        assertEquals("0.0s", wtStepDuration(-20))
    }
}
