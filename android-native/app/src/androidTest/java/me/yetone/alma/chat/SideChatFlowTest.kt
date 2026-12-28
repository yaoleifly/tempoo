package me.yetone.alma.chat

import android.graphics.Bitmap
import android.os.ParcelFileDescriptor
import androidx.activity.compose.setContent
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.click
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createEmptyComposeRule
import androidx.compose.ui.test.onLast
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.test.performTextReplacement
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import java.io.File
import java.time.Instant
import java.util.concurrent.CopyOnWriteArrayList
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.runBlocking
import me.yetone.alma.agents.AgentComposerDrafts
import me.yetone.alma.agents.AgentPaneView
import me.yetone.alma.agents.AgentsModel
import me.yetone.alma.agents.HerdrPane
import me.yetone.alma.agents.LocalHerdrComputer
import me.yetone.alma.app.AlmaActivity
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.networking.ThreadEvent
import me.yetone.alma.networking.ThreadSocket
import me.yetone.alma.pairing.Pairing
import me.yetone.alma.pairing.PairingLink
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.SocketMessage
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/** A side chat's page: what it asks of the computer, what its turns may do,
 *  and what goes back to the chat it is beside. */
@RunWith(AndroidJUnit4::class)
class SideChatFlowTest {
    @get:Rule val rule = createEmptyComposeRule()

    /** A computer with a chat of two messages, and Claude done in a pane;
     *  [machine]: the pane is on one Herdr alone is connected to. */
    private class Computer(val knowsSideChats: Boolean = true, val model: String = "here", val machine: String? = null) : Backend {
        class Asked(val method: String, val path: String, val body: JsonValue?)

        val asked = CopyOnWriteArrayList<Asked>()
        val frames = CopyOnWriteArrayList<JsonValue>()
        /** What was listened to on it. */
        val sockets = CopyOnWriteArrayList<String>()
        /** The side chats made, by id: their rows. */
        val made = LinkedHashMap<String, JsonValue>()
        var refusesChanges = false
        override val displayName = "Mac mini"
        override val isEncrypted = true

        private fun json(v: JsonValue, status: Int = 200) = HttpResponse(status, mapOf("content-type" to "application/json"), v.encoded())
        private val none = HttpResponse(404, mapOf("content-type" to "application/json"), """{"error":"Route not found"}""".toByteArray())
        private fun obj(s: String) = JsonValue.parse(s)!!
        private fun message(id: String, thread: String, role: String, text: String) = obj(
            """{"id":"$id","threadId":"$thread","createdAt":"2026-12-28T00:00:00.000Z","metadata":{},
               "message":{"role":"$role","parts":[{"type":"text","text":"$text","state":"done"}]}}""",
        )
        private fun row(id: String, title: String, path: List<String>, meta: Map<String, JsonValue>) = JsonValue.of(
            "id" to id, "title" to title, "createdAt" to "2026-12-28T00:00:00.000Z", "updatedAt" to "2026-12-28T00:00:00.000Z",
            "metadata" to JsonValue.Obj(meta + mapOf("activePath" to JsonValue.Arr(path.map { JsonValue.Str(it) }))),
        )
        private fun with(row: JsonValue, messages: List<JsonValue>) =
            JsonValue.Obj(row.obj!! + mapOf("messages" to JsonValue.Arr(messages), "messagesTotal" to JsonValue.wrap(messages.size), "messagesOffset" to JsonValue.wrap(0)))

        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            val said = body?.let { JsonValue.parse(it) }
            asked += Asked(method, path, said)
            val plain = path.substringBefore('?')
            val id = Regex("^/api/threads/([^/]+)$").find(plain)?.groupValues?.get(1)
            return when {
                plain == "/api/threads/main/branch" -> {
                    val meta = if (!knowsSideChats) emptyMap()
                    else mapOf("side" to JsonValue.of("parent" to "main", "base" to 2, "run" to (said?.get("side")?.get("run")?.bool ?: false)))
                    json(row("side-1", said?.get("title")?.string ?: "", listOf("c1", "c2"), meta).also { made["side-1"] = it }, 201)
                }
                method == "POST" && plain == "/api/threads" -> {
                    val about = said?.get("sideChat")
                    val meta = if (!knowsSideChats || about == null) emptyMap() else mapOf(
                        "sideChat" to about,
                        "side" to JsonValue.of("parent" to SideAgent.from(about)!!.parent, "base" to 0, "run" to (said["side"]?.get("run")?.bool ?: false)),
                    )
                    json(row("side-2", said?.get("title")?.string ?: "", emptyList(), meta).also { made["side-2"] = it }, 201)
                }
                method == "GET" && id == "main" -> json(with(row("main", "Release notes", listOf("m1", "m2"), emptyMap()), listOf(
                    message("m1", "main", "user", "Why does the archive fail on CI?"),
                    message("m2", "main", "assistant", "The script writes to /tmp, which the sandbox refuses. It now uses the build folder."),
                )))
                method == "GET" && id in made -> json(with(made.getValue(id!!), if (id == "side-1") listOf(
                    message("c1", id, "user", "Why does the archive fail on CI?"), message("c2", id, "assistant", "The script writes to /tmp."),
                ) else emptyList()))
                method == "PUT" && id in made -> if (refusesChanges) json(obj("""{"error":"The database is locked"}"""), 500) else json(made.getValue(id!!))
                method == "DELETE" && id in made -> { made.remove(id); json(obj("""{"success":true}""")) }
                plain == "/api/side-chats" -> if (!knowsSideChats) none else json(obj(
                    """[{"id":"side-0","title":"Which folder is it?","parent":"main","base":2,"run":false,"isGenerating":false,"updatedAt":"2026-12-27T00:00:00.000Z"}]""",
                ))
                plain == "/api/refs/snippets" -> json(obj("""{"id":"s1","uri":"alma://snippet/s1"}"""), 201)
                plain == "/api/herdr/chat/context" -> json(obj("""{"session_id":"s-p3","text":"# The session so far","items":2}"""))
                plain == "/api/herdr/chat" -> json(JsonValue.of("session_id" to "s-p3", "page" to JsonValue.of(
                    "start" to 0, "end" to 2000,
                    "items" to JsonValue.Arr(listOf(
                        JsonValue.of("id" to "c1", "kind" to "user", "text" to "Fix the archive on CI."),
                        JsonValue.of("id" to "c2", "kind" to "assistant", "text" to "Done. The archive goes to the build folder now."),
                    )),
                )))
                // Taken: one refused comes back into the next test's field.
                plain == "/api/herdr/rpc" && said?.get("method")?.string == "agent.prompt" -> json(obj("""{"result":{}}"""))
                plain == "/api/herdr/info" -> json(obj("""{"online":true}"""))
                plain == "/api/settings" -> json(obj("""{"chat":{"defaultModel":"p:$model"}}"""))
                plain == "/api/models" -> json(obj("""{"data":[{"id":"$model","providerId":"p","providerName":"P","name":"$model"}]}"""))
                else -> none
            }
        }

        /** The files read from it. */
        val read = CopyOnWriteArrayList<String>()

        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> {
            read += path
            val chunks = Channel<ByteArray>(1)
            chunks.trySend("# The archive\n\nFrom the disk of $model.\n".toByteArray())
            chunks.close()
            return RelayResponseHead(200, emptyMap()) to TunnelBody(chunks) {}
        }

        override suspend fun socket(path: String): BackendSocket {
            sockets += path
            val herdr = path.startsWith("/ws/herdr?")
            val on = machine?.let { ""","machine":"$it"""" }.orEmpty()
            val ch = Channel<SocketMessage>(Channel.UNLIMITED)
            if (herdr) ch.trySend(SocketMessage.Text(
                """{"type":"snapshot","seq":1,"snapshot":{"version":"0.9.0",
                    "workspaces":[{"workspace_id":"w1","label":"alma","tab_count":1$on}],
                    "tabs":[{"tab_id":"t3","workspace_id":"w1","number":1,"label":"Archive","agent_status":"done"}],
                    "panes":[{"pane_id":"p3","tab_id":"t3","workspace_id":"w1","agent":"claude","agent_status":"done","cwd":"/work/alma",
                              "turn_title":"Fix the archive","agent_session":{"agent":"claude","kind":"id","value":"s-p3"}}]}}""",
            ))
            return object : BackendSocket {
                override val messages = ch
                override suspend fun send(text: String) { if (!herdr) JsonValue.parse(text)?.let { frames += it } }
                override suspend fun close() { ch.close() }
            }
        }

        override suspend fun shutdown() {}

        fun prompts() = asked.filter { it.path.startsWith("/api/herdr/rpc") && it.body?.get("method")?.string == "agent.prompt" }
            .map { it.body!!["params"]?.get("text")?.string.orEmpty() }
        fun turns() = frames.filter { it["type"]?.string == "generate_response" }.map { it["data"]!! }
        fun asked(method: String, path: String) = asked.filter { it.method == method && it.path.substringBefore('?') == path }
    }

    private val ins = InstrumentationRegistry.getInstrumentation()
    private var live: ThreadSocket? = null
    private val agents = mutableListOf<AgentsModel>()

    private lateinit var language: String

    @Before fun moves() {
        shell("settings put global animator_duration_scale 1")
        main { language = L10n.choice; L10n.set(L10n.EN) }
    }

    @After fun close() {
        runBlocking { live?.stop() }
        main { AppModel.ASIDE_RESTS_MS = 30_000L }
        agents.forEach { it.stop() }
        main { L10n.set(language) }
        AgentComposerDrafts.save(null, "p3", "", emptyList())
    }

    private fun appOn(computer: Computer): AppModel {
        val socket = ThreadSocket(computer)
        live = socket
        runBlocking { socket.start() }
        until("the link is up") { socket.isConnected }
        lateinit var app: AppModel
        ins.runOnMainSync {
            app = AppModel()
            app.useBackendForTesting(computer, asBackend = true, live = socket)
        }
        return app
    }

    private fun until(what: String, ok: () -> Boolean) {
        val end = System.currentTimeMillis() + 15_000
        while (!ok()) { assertTrue(what, System.currentTimeMillis() < end); Thread.sleep(50) }
    }

    private fun shown(what: String) = rule.onAllNodes(hasText(what, substring = true), useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()
    private fun awaitShown(what: String) = rule.waitUntil(what, 15_000) { shown(what) }
    private fun field() = rule.onAllNodes(hasSetTextAction()).onLast()
    private fun written() = field().fetchSemanticsNode().config.getOrNull(SemanticsProperties.EditableText)?.text.orEmpty()
    private fun send(words: String) {
        field().performTextInput(words)
        tapSend()
    }

    /** Once it stands still: it rides up with the keyboard the words brought,
     *  and a tap at where it was a frame ago lands on the chat, which puts
     *  the keyboard away again. */
    private fun tapSend() {
        val button = rule.onAllNodes(hasContentDescription("Send")).onLast()
        var at = button.fetchSemanticsNode().boundsInWindow
        var still = 0
        val end = System.currentTimeMillis() + 5_000
        while (still < 4 && System.currentTimeMillis() < end) {
            Thread.sleep(60)
            val now = button.fetchSemanticsNode().boundsInWindow
            still = if (now == at) still + 1 else 0
            at = now
        }
        button.performClick()
    }

    /** The computer's answer to the turn under way in [model]. */
    private fun answer(model: ThreadModel, id: String, text: String, asked: String? = null, asks: String = "") = ins.runOnMainSync {
        fun row(id: String, role: String, words: String, meta: String) = model.handle(ThreadEvent.local("message_added", JsonValue.parse(
            """{"id":"$id","threadId":"${model.threadId}","createdAt":"${Instant.now()}","metadata":$meta,
               "message":{"role":"$role","parts":[{"type":"text","text":${JsonValue.Str(words).encoded().decodeToString()},"state":"done"}]}}""",
        )!!))
        if (asked != null) row("u-$id", "user", asks, """{"optimisticId":"$asked"}""")
        row(id, "assistant", text, "{}")
        model.handle(ThreadEvent.local("thread_generating", JsonValue.parse("""{"isGenerating":false}""")!!))
    }

    /** Taps [word] where it is drawn. */
    private fun tapWord(word: String) {
        val node = rule.onAllNodes(hasText(word, substring = true), useUnmergedTree = true).onLast()
        val laid = mutableListOf<androidx.compose.ui.text.TextLayoutResult>()
        val lay = node.fetchSemanticsNode().config[androidx.compose.ui.semantics.SemanticsActions.GetTextLayoutResult].action!!
        main { lay(laid) }
        val text = laid.single().layoutInput.text.text
        val at = laid.single().getBoundingBox(text.indexOf(word) + word.length / 2).center
        node.performTouchInput { click(at) }
    }

    private var dark by mutableStateOf(false)
    private fun tagged(tag: String) = rule.onAllNodes(hasTestTag(tag)).fetchSemanticsNodes().isNotEmpty()

    private fun page(app: AppModel, content: @Composable () -> Unit, then: () -> Unit) {
        ActivityScenario.launch(AlmaActivity::class.java).use { scenario ->
            scenario.onActivity { a ->
                a.setContent { CompositionLocalProvider(LocalApp provides app, LocalDark provides dark) { ProvideGlass(content = content) } }
            }
            rule.waitUntil("the page", 20_000) { rule.onAllNodes(hasSetTextAction()).fetchSemanticsNodes().isNotEmpty() }
            // What was on screen says more than the line that gave up.
            try { then() } catch (e: Throwable) { runCatching { shot("failed") }; throw e }
        }
    }

    /** As someone reading Chinese in the dark has it. */
    private fun shotInChinese(name: String) {
        main { dark = true; L10n.set(L10n.ZH) }
        rule.waitForIdle()
        Thread.sleep(700)
        shot(name)
        main { dark = false; L10n.set(L10n.EN) }
        rule.waitForIdle()
    }

    private fun <T> main(f: () -> T): T {
        var out: Result<T>? = null
        ins.runOnMainSync { out = runCatching(f) }
        return out!!.getOrThrow()
    }

    @Test fun besideAChat() {
        val computer = Computer()
        val app = appOn(computer)
        val chat = main { app.threadModel("main") }
        until("the chat is read") { main { chat.loaded && chat.messages.size == 2 } }
        var open by mutableStateOf<SideChatAsk?>(main { SideChatAsk.beside(app, chat) })
        page(app, {
            ChatView(app, chat)
            open?.let { SideChatSheet(it) { open = null } }
        }) {
            rule.waitUntil("the side chat", 10_000) { tagged("sideChatPage") }
            awaitShown("Which folder is it?")
            shot("side-empty")
            assertTrue("nothing is made until something is asked", computer.made.isEmpty())

            send("Which folder is that?")
            until("the question went out") { computer.turns().isNotEmpty() }
            val branch = computer.asked("POST", "/api/threads/main/branch").single().body!!
            assertEquals("m2", branch["targetMessageId"]?.string)
            assertEquals("Which folder is that?", branch["title"]?.string)
            assertEquals(false, branch["side"]?.get("run")?.bool)
            val first = computer.turns().single()
            assertEquals("side-1", first["threadId"]?.string)
            assertEquals(true, first["readOnly"]?.bool)
            assertEquals(listOf("Read", "Grep", "Glob"), first["tools"]?.array?.map { it.string })

            val side = main { app.openThreadModel("side-1") }!!
            val mine = main { side.messages.last { it.role == MessageRole.User }.id }
            answer(side, "a1", "The build folder: `build/`, beside the script.", asked = mine, asks = "Which folder is that?")
            awaitShown("beside the script")
            rule.waitUntil("Bring Back", 5_000) { shown("Bring Back") }
            Thread.sleep(600)
            shot("side-answered")
            shotInChinese("side-answered-zh")
            assertEquals(listOf("u-a1", "a1"), main { side.sideOwn(side.messages) }.map { it.id })

            // Let it run commands: kept with the thread, and the next turn is free.
            rule.onNode(hasText("Can run commands"), useUnmergedTree = true).performClick()
            until("the switch is kept") { computer.asked("PUT", "/api/threads/side-1").isNotEmpty() }
            val put = computer.asked("PUT", "/api/threads/side-1").last().body!!
            assertEquals(true, put["skipUpdatedAt"]?.bool)
            assertEquals(SideRecord("main", 2, true), SideRecord.from(put["metadata"]?.get("side")))
            send("List it")
            until("the second question went out") { computer.turns().size == 2 }
            assertNull(computer.turns().last()["readOnly"])
            answer(side, "a2", "`Alma.xcarchive`, and nothing else.")
            awaitShown("nothing else")
            rule.waitUntil("Bring Back", 5_000) { shown("Bring Back") }

            rule.onNode(hasTestTag("sideChatBringBack")).performClick()
            rule.waitUntil("the page is gone", 10_000) { !tagged("sideChatPage") }
            val kept = computer.asked("POST", "/api/refs/snippets").single().body!!
            assertEquals("side-1", kept["threadId"]?.string)
            val text = kept["text"]!!.string!!
            assertTrue(text, text.startsWith("User: Which folder is that?\n\nAssistant: The build folder"))
            assertFalse("the copies are not its own", text.contains("/tmp"))
            rule.waitUntil("the reference is in the composer", 5_000) { written().contains("Which folder is that?") }
            Thread.sleep(600)
            shot("side-brought-back")
        }
    }

    @Test fun aSwitchThatIsNotKeptGoesBack() {
        val computer = Computer()
        val app = appOn(computer)
        val chat = main { app.threadModel("main") }
        until("the chat is read") { main { chat.loaded } }
        val side = main { SideChatAsk.beside(app, chat, question = "Why?").also { it.begin(it.first!!) } }.first!!.model
        until("the question went out") { computer.turns().isNotEmpty() }
        computer.refusesChanges = true
        runBlocking(Dispatchers.Main) { side.allowCommands(true) }
        assertEquals(false, main { side.side!!.canRun })
        assertEquals("The database is locked", main { side.lastError })
    }

    private fun started(computer: Computer, use: (AgentsModel) -> Unit): HerdrPane {
        val a = main { AgentsModel(computer, CoroutineScope(SupervisorJob() + Dispatchers.Main)).also { use(it); it.start() } }
        agents += a
        until("herdr answered") { main { a.snapshot.panes.isNotEmpty() } }
        return main { a.snapshot.panes.single() }
    }

    private fun session(app: AppModel, computer: Computer): SideAgent {
        val pane = started(computer) { app.useAgentsForTesting(it) }
        return main { app.sideAgent(pane, null, "Fix the archive") }!!
    }

    /** [computer] as another paired one, "Studio", and the pane there. */
    private fun peer(app: AppModel, computer: Computer): HerdrPane = started(computer) {
        val link = PairingLink(java.net.URI("https://peer.local"), e2e = false, code = "")
        app.devUsePeer(Pairing("mac2", link, Instant.now(), "Studio"), it)
    }

    private fun ask(app: AppModel, pane: HerdrPane, computer: String?, question: String? = null) =
        main { app.sideAsk(pane, computer, "Fix the archive", question = question) { _, _ -> } }!!

    private fun settled(ask: SideChatAsk) = runBlocking(Dispatchers.Main) { ask.settle() }!!

    @Test fun aboutAnAgent() {
        val computer = Computer()
        val app = appOn(computer)
        val about = session(app, computer)
        assertEquals("agent:local:s-p3", about.parent)
        page(app, { AgentPaneView("p3") }) {
            awaitShown("The archive goes to the build folder now.")
            field().performTextInput("/si")
            awaitShown("Ask about this session without interrupting the agent")
            shotInChinese("side-agent-command-zh")
            field().performTextReplacement("/side What did it change?")
            tapSend()
            rule.waitUntil("the side chat", 10_000) { tagged("sideChatPage") }
            until("the question went out") { computer.turns().isNotEmpty() }
            val made = computer.asked("POST", "/api/threads").single().body!!
            assertEquals(about.parent, SideAgent.from(made["sideChat"])!!.parent)
            val turn = computer.turns().single()
            assertEquals("side-2", turn["threadId"]?.string)
            assertEquals("# The session so far", turn["ephemeralContext"]?.string)
            assertEquals(true, turn["readOnly"]?.bool)
            assertTrue(computer.asked.any { it.path == "/api/herdr/chat/context?pane=p3&files=1" })
            assertTrue("the agent is not told", computer.asked.none { it.path.startsWith("/api/herdr/rpc") && it.body?.get("method")?.string == "agent.prompt" })

            val side = main { app.openThreadModel("side-2") }!!
            answer(side, "a1", "Only the archive script: it writes to the build folder now.", asked = main { side.messages.last { it.role == MessageRole.User }.id }, asks = "What did it change?")
            rule.waitUntil("Bring Back", 10_000) { shown("Bring Back") }
            Thread.sleep(1_200)
            shot("side-agent")
            rule.onNode(hasTestTag("sideChatBringBack")).performClick()
            rule.waitUntil("the page is gone", 10_000) { !tagged("sideChatPage") }
            awaitShown("From a side chat about this session:")
            Thread.sleep(600)
            shot("side-agent-back")
            field().performTextInput("Keep that")
            tapSend()
            until("it goes to the agent with the next message") { computer.prompts().isNotEmpty() }
            val told = computer.prompts().single()
            assertTrue(told, told.contains("Only the archive script: it writes to the build folder now."))
            assertTrue(told, told.trimEnd().endsWith("Keep that"))
        }
    }

    /** An Alma that knows no side chats makes an ordinary chat of it, which
     *  would stand in the list and run anything. */
    @Test fun aComputerTooOldForOne() {
        val computer = Computer(knowsSideChats = false)
        val app = appOn(computer)
        val about = session(app, computer)
        assertEquals("agent:local:s-p3", about.parent)
        val pane = main { app.agents(null)!!.snapshot.panes.single() }
        val ask = ask(app, pane, null, "What did it change?")
        val side = main { ask.also { it.begin(it.first!!) } }.first!!.model
        until("the chat it made is gone again") { computer.asked("DELETE", "/api/threads/side-2").isNotEmpty() }
        until("it is said") { main { side.lastError } == "Update Alma on your computer to use side chats here." }
        assertTrue(computer.turns().isEmpty())
    }

    // MARK: an agent on another computer

    /** Its session and folder are there, so the side chat is too: made, asked
     *  and answered by that computer's Alma, as its own desktop does. */
    @Test fun aboutAnAgentOnAnotherComputer() {
        val here = Computer()
        val there = Computer(model = "there")
        val app = appOn(here)
        val pane = peer(app, there)
        val ask = ask(app, pane, "mac2", "What did it change?")
        assertNull("not known yet where it runs", ask.first)
        val shown = settled(ask)
        val far = shown.home.app
        assertTrue(far !== app && far.root === app)
        assertEquals("those from before are still listed", listOf("agent:local:s-p3", "agent:mac2:s-p3"), ask.homes.map { it.parent })
        assertTrue(ask.homes[1].app === app)
        main { ask.begin(shown) }
        until("the question went out") { there.turns().isNotEmpty() }

        val about = SideAgent.from(there.asked("POST", "/api/threads").single().body!!["sideChat"])!!
        assertEquals("local", about.host)
        assertFalse(about.away)
        val turn = there.turns().single()
        assertEquals("it reads that computer's files", true, turn["readOnly"]?.bool)
        assertEquals(listOf("Read", "Grep", "Glob"), turn["tools"]?.array?.map { it.string })
        assertEquals("# The session so far", turn["ephemeralContext"]?.string)
        assertEquals("p:there", main { far.selectedModel })
        assertTrue(there.asked.any { it.path == "/api/herdr/chat/context?pane=p3&files=1" })
        assertTrue(here.made.isEmpty())
        assertTrue(here.turns().isEmpty())
        assertTrue(here.asked.none { it.path.startsWith("/api/herdr/chat/context") })

        // The computer on screen is as it was.
        assertNull(main { app.selectedModel })
        assertNull(main { app.openThreadModel("side-2") })
        assertTrue(main { app.threads.isEmpty() })

        // It opens again at once, and it is the same one.
        main { ask.remember(shown) }
        assertTrue(ask(app, pane, "mac2").first!!.model === shown.model)
    }

    /** Its Alma is older than side chats: as it was, from the computer on
     *  screen, with the session's words and no tools. */
    @Test fun thatComputersAlmaIsTooOld() {
        val here = Computer()
        val there = Computer(knowsSideChats = false)
        val app = appOn(here)
        val ask = ask(app, peer(app, there), "mac2", "What did it change?")
        val shown = settled(ask)
        assertTrue(shown.home.app === app)
        assertEquals(listOf("agent:mac2:s-p3"), ask.homes.map { it.parent })
        main { ask.begin(shown) }
        until("the question went out") { here.turns().isNotEmpty() }
        assertEquals(true, here.turns().single()["noTools"]?.bool)
        assertEquals("# The session so far", here.turns().single()["ephemeralContext"]?.string)
        assertTrue(there.made.isEmpty())
        assertTrue(there.turns().isEmpty())
    }

    /** A machine Herdr alone is connected to has no Alma: as it was, and
     *  nothing is asked first. */
    @Test fun aMachineWithoutAlma() {
        val here = Computer()
        val there = Computer(machine = "build-box")
        val app = appOn(here)
        val first = ask(app, peer(app, there), "mac2").first!!
        assertTrue(first.home.app === app)
        assertEquals(true, first.home.agent?.away)
        assertTrue(there.asked.none { it.path.startsWith("/api/side-chats") })
    }

    /** Commands there are asked about there, and only then does the phone
     *  say it can answer; closed, it stops listening until the next one. */
    @Test fun itListensOnlyWhileOneIsOpen() {
        val here = Computer()
        val there = Computer()
        val app = appOn(here)
        val ask = ask(app, peer(app, there), "mac2")
        val shown = settled(ask)
        val far = shown.home.app
        main { far.holdThreadModel(shown.model) }
        fun listened() = there.sockets.filter { !it.startsWith("/ws/herdr") }
        until("it listens") { listened().any { it.startsWith("/ws/threads") } }
        assertTrue(listened().toString(), listened().all { it.startsWith("/ws/threads") })
        runBlocking(Dispatchers.Main) { shown.model.send("What did it change?", emptyList()) }
        until("the question went out") { there.turns().isNotEmpty() }
        runBlocking(Dispatchers.Main) { shown.model.allowCommands(true) }
        until("it answers for commands") { listened().any { it.contains("approval") } }
        assertTrue(here.sockets.none { it.contains("approval") })

        main { AppModel.ASIDE_RESTS_MS = 50L }
        val mine = main { shown.model.messages.last { it.role == MessageRole.User }.id }
        answer(shown.model, "a1", "The build folder.", asked = mine, asks = "What did it change?")
        main { far.dropThreadModel(shown.model) }
        until("it stopped") { main { !far.isListening } }
        assertTrue(main { app.aside("mac2") } === far)
        assertTrue(main { far.isListening })
    }

    /** The page: asked in the session there, answered there, and brought
     *  back to it. */
    @Test fun besideAnAgentOnAnotherComputer() {
        val here = Computer()
        val there = Computer(model = "there")
        val app = appOn(here)
        val pane = peer(app, there)
        page(app, { CompositionLocalProvider(LocalHerdrComputer provides "mac2") { AgentPaneView(pane.id) }; FileViewerHost() }) {
            awaitShown("The archive goes to the build folder now.")
            until("it was asked ahead") { main { app.runsSideChats("mac2") } == true }
            field().performTextReplacement("/side What did it change?")
            tapSend()
            rule.waitUntil("the side chat", 10_000) { tagged("sideChatPage") }
            until("the question went out there") { there.turns().isNotEmpty() }
            assertTrue(here.turns().isEmpty())
            val far = main { app.aside("mac2") }!!
            val side = main { far.openThreadModel("side-2") }!!
            assertTrue("it is the chat on screen", main { app.visibleThread } === side)
            answer(side, "a1", "On Studio: only the archive script, it writes to `build/` now. All of it: [archive.md](/work/alma/archive.md)", asked = main { side.messages.last { it.role == MessageRole.User }.id }, asks = "What did it change?")
            rule.waitUntil("Bring Back", 10_000) { shown("Bring Back") }
            // The one kept on the computer on screen is in the list too.
            Thread.sleep(1_200)
            shot("side-far")
            shotInChinese("side-far-zh")
            // The file it names is on that computer, and opened from there.
            tapWord("archive.md")
            until("the file was read there") { there.read.isNotEmpty() }
            assertTrue(there.read.toString(), there.read.single().contains("archive.md"))
            assertTrue(here.read.isEmpty())
            awaitShown("From the disk of there.")
            shot("side-far-file")
            main { FileViewer.close() }
            rule.onNode(hasTestTag("sideChatBringBack")).performClick()
            rule.waitUntil("the page is gone", 10_000) { !tagged("sideChatPage") }
            awaitShown("From a side chat about this session:")
            Thread.sleep(600)
            shot("side-far-back")
            field().performTextInput("Keep that")
            tapSend()
            until("it goes to the agent there with the next message") { there.prompts().isNotEmpty() }
            assertTrue(there.prompts().single().contains("On Studio: only the archive script"))
            assertTrue(here.prompts().isEmpty())
        }
    }

    private fun shell(command: String): String =
        ParcelFileDescriptor.AutoCloseInputStream(ins.uiAutomation.executeShellCommand(command)).use { it.readBytes().decodeToString() }

    private fun shot(name: String) {
        val dir = File(ins.targetContext.getExternalFilesDir(null), "side-shots").apply { mkdirs() }
        File(dir, "$name.png").outputStream().use { ins.uiAutomation.takeScreenshot().compress(Bitmap.CompressFormat.PNG, 100, it) }
    }
}
