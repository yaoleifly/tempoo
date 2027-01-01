package me.yetone.alma.lead

import kotlinx.coroutines.runBlocking
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.networking.LeadAgentOption
import me.yetone.alma.networking.LeadApi
import me.yetone.alma.networking.LeadAsk
import me.yetone.alma.networking.LeadAskAnswer
import me.yetone.alma.networking.LeadChild
import me.yetone.alma.networking.LeadComputer
import me.yetone.alma.networking.LeadHandoffTo
import me.yetone.alma.networking.LeadJson
import me.yetone.alma.networking.LeadLinks
import me.yetone.alma.networking.LeadLinksReply
import me.yetone.alma.networking.LeadOpen
import me.yetone.alma.networking.LeadTargets
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.After
import org.junit.Before
import org.junit.Test
import java.util.Locale

class LeadTest {
    private val was = Locale.getDefault()
    @Before fun english() = Locale.setDefault(Locale.US)
    @After fun restore() = Locale.setDefault(was)

    private fun links(json: String): LeadLinks = (LeadJson.links(JsonValue.parse(json)) as LeadLinksReply.Full).links

    private val now = 1_765_000_000_000L

    private val fixture = """
    {"etag":"e7","ref":"alma:t1",
     "lead":{"ref":"alma:t1","title":"Ship v2","goal":"Ship the v2 site","active":true,"createdAt":1765000000000,"open":{"threadId":"t1"}},
     "children":[
       {"ref":"herdr:a1b2c3d4e5f60718/p9","n":2,"agent":"claude","kind":"herdr","computer":{"id":"a1b2c3d4e5f60718","label":"Mac mini"},
        "title":"API","origin":"spawn","state":"needs_you","lastReply":"Which port?","updatedAt":${now - 180_000},"archived":false,
        "open":{"pane":"p9","computer":{"id":"a1b2c3d4e5f60718","label":"Mac mini"}}},
       {"ref":"alma:t2","n":1,"agent":"alma","kind":"alma","computer":null,"title":"Copy","origin":"spawn","state":"working",
        "lastReply":null,"updatedAt":${now - 30_000},"archived":false,"open":{"threadId":"t2"}},
       {"ref":"herdr:p3","n":3,"agent":"codex","kind":"herdr","computer":null,"title":"Old","origin":"attach","state":"done",
        "lastReply":"done","updatedAt":${now - 7_200_000},"archived":true,"open":{"pane":"p3"}},
       {"ref":"herdr:p4","n":4,"agent":"pi","kind":"herdr","computer":null,"title":"Tests","origin":"spawn","state":"done",
        "updatedAt":${now - 90_000_000},"archived":false,"open":{"pane":"p4"}}
     ],
     "ledBy":{"ref":"herdr:p1","title":"Parent","goal":"","active":true,"createdAt":0,"open":{"pane":"p1"}},
     "handoffFrom":{"ref":"alma:t0","agent":"alma","kind":"alma","computer":null,"title":"Earlier","at":1,"open":{"threadId":"t0"}},
     "handoffTo":[{"ref":"herdr:a1b2c3d4e5f60718/p7","agent":"claude","kind":"herdr","computer":{"id":"a1b2c3d4e5f60718","label":"Mac mini"},
        "title":"Next","at":2,"open":{"pane":"p7","computer":{"id":"a1b2c3d4e5f60718","label":"Mac mini"}}}]
    }
    """

    @Test fun decodesLinks() {
        val l = links(fixture)
        assertEquals("e7", l.etag)
        assertEquals("Ship the v2 site", l.lead?.goal)
        assertTrue(l.lead?.active == true)
        // Ordered by n.
        assertEquals(listOf(1, 2, 3, 4), l.children.map { it.n })
        val api = l.children[1]
        assertEquals("needs_you", api.state)
        assertEquals("Mac mini", api.computer?.label)
        assertEquals(LeadOpen(pane = "p9", computer = LeadComputer("a1b2c3d4e5f60718", "Mac mini")), api.open)
        assertNull(l.children[0].computer)
        assertNull(l.children[0].lastReply)
        assertEquals(3, l.shown.size)
        assertEquals(listOf("Old"), l.archived.map { it.title })
        assertEquals("p1", l.ledBy?.open?.pane)
        assertEquals("t0", l.handoffFrom?.open?.threadId)
        assertEquals(1, l.handoffTo.size)
        assertFalse(l.isEmpty)
    }

    @Test fun decodesOtherReplies() {
        assertEquals(LeadLinksReply.Unchanged, LeadJson.links(JsonValue.parse("""{"unchanged":true}""")))
        assertNull(LeadJson.links(JsonValue.parse("[1]")))
        val empty = links("""{"etag":"e","ref":"herdr:p1","lead":null,"children":[],"ledBy":null,"handoffFrom":null,"handoffTo":[]}""")
        assertTrue(empty.isEmpty)
        assertFalse(Lead.showsStrip(empty))
        // Lead mode on before the first thread: the strip shows it took.
        val modeOnly = links("""{"etag":"e","ref":"herdr:p1","lead":{"ref":"herdr:p1","title":"","goal":"","active":true,"createdAt":1,"open":{}},"children":[],"ledBy":null,"handoffFrom":null,"handoffTo":[]}""")
        assertTrue(Lead.showsStrip(modeOnly))
        // A child without the optional fields still reads.
        val c = LeadJson.child(JsonValue.parse("""{"ref":"alma:x"}"""))!!
        assertEquals("alma", c.agent)
        assertEquals("alma", c.kind)
        assertEquals("idle", c.state)
        assertFalse(c.archived)
    }

    /** The chats a lead has put away come beside the leads (Discord: jym). */
    @Test fun decodesChildThreads() {
        assertEquals(listOf("a", "b"), LeadJson.childThreads(JsonValue.parse("""{"leads":[],"childThreads":["a","b",3]}""")))
        assertTrue(LeadJson.childThreads(JsonValue.parse("""{"leads":[]}""")).isEmpty())
    }

    @Test fun decodesAllAndTargets() {
        val all = LeadJson.all(JsonValue.parse("""{"leads":[{"ref":"alma:t1","title":"Ship","goal":"g","active":true,"open":{"threadId":"t1"},
            "counts":{"total":4,"working":1,"needs_you":2,"done":1}}]}"""))
        assertEquals(1, all.size)
        assertEquals(2, all[0].needsYou)
        assertEquals(4, all[0].total)
        val t = LeadJson.targets(JsonValue.parse("""{"agents":[{"id":"codex","label":"Codex","installed":true},{"id":"alma","label":"Alma","installed":true},
            {"id":"agy","label":"Antigravity","installed":false}],"computers":[
            {"id":"aaaa","label":"MacBook","state":"online","agents":[{"id":"opencode","label":"OpenCode","installed":true},{"id":"grok","label":"Grok Build","installed":true},{"id":"claude","label":"Claude Code","installed":false}]},
            {"id":"bbbb","label":"Mac mini","state":"online"}],
            "cwd":"/src/app","projectId":null,"defaultAgent":"claude"}"""))
        assertEquals(listOf("alma", "codex"), HandOff.installed(t).map { it.id })
        assertEquals(listOf("alma", "opencode", "grok"), HandOff.installed(t, "aaaa").map { it.id })
        assertEquals(listOf("alma", "codex"), HandOff.installed(t, "bbbb").map { it.id })
        assertEquals("opencode", HandOff.reconcileAgent(t, "codex", "aaaa"))
        assertEquals("opencode", HandOff.reconcileAgent(t, "alma", "aaaa"))
        val fresh = LeadJson.targets(JsonValue.parse("""{"agents":[{"id":"alma","label":"Alma","installed":true}],
            "computers":[{"id":"bbbb","label":"Mac mini","state":"online","agents":[{"id":"omp","label":"omp","installed":true},{"id":"devin","label":"Devin","installed":true}]}],
            "cwd":null,"projectId":null,"defaultAgent":"alma"}"""))
        val merged = HandOff.mergeComputerAgents(t, fresh, "bbbb")
        assertEquals(listOf("alma", "omp", "devin"), HandOff.installed(merged, "bbbb").map { it.id })
        assertEquals("omp", HandOff.reconcileAgent(merged, "codex", "bbbb"))
        // The default isn't installed: the first installed one.
        assertEquals("alma", HandOff.defaultAgent(t))
        assertEquals("/src/app", t.cwd)
        assertNull(t.projectId)
        assertEquals(2, t.computers.size)
        assertEquals("omp", LeadL.agent("omp"))
        assertEquals("Amp", LeadL.agent("amp"))
        assertEquals("OpenCode", LeadL.agent("opencode"))
        assertEquals("Devin", LeadL.agent("devin"))
        assertEquals("Hermes", LeadL.agent("hermes"))
        assertEquals("Antigravity", LeadL.agent("agy"))
        assertEquals("Grok Build", LeadL.agent("grok"))
        assertEquals("CodeBuddy Code", LeadL.agent("codebuddy"))
    }

    @Test fun handoffRequest() {
        val t = LeadTargets(listOf(LeadAgentOption("claude", "Claude Code", true)), emptyList(), "/src", "proj1", "claude")
        assertEquals(LeadHandoffTo("claude", "bbbb", cwd = "/x"), HandOff.to(t, "claude", "bbbb", " /x "))
        assertEquals(LeadHandoffTo("claude", null, cwd = null), HandOff.to(t, "claude", null, ""))
        assertEquals(LeadHandoffTo("alma", null, projectId = "proj1"), HandOff.to(t, "alma", "bbbb", "/src")) // an Alma chat runs on its own computer (Discord: jym)
        val body = LeadJson.handoffBody("herdr:p1", LeadHandoffTo("codex", cwd = "/src"), "  keep going ")
        assertEquals("herdr:p1", body["from"]?.string)
        assertEquals("codex", body["to"]?.get("agent")?.string)
        assertEquals("/src", body["to"]?.get("cwd")?.string)
        assertNull(body["to"]?.get("computer"))
        assertEquals("keep going", body["note"]?.string)
        assertNull(LeadJson.handoffBody("alma:t", LeadHandoffTo("alma"), " ")["note"])
    }

    @Test fun states() {
        assertEquals(LeadTone.NeedsYou, Lead.tone("needs_you"))
        assertEquals(LeadTone.Working, Lead.tone("working"))
        assertEquals(LeadTone.Starting, Lead.tone("starting"))
        assertEquals(LeadTone.Done, Lead.tone("done"))
        assertEquals(LeadTone.Quiet, Lead.tone("idle"))
        assertEquals(LeadTone.Quiet, Lead.tone("error"))
        assertEquals(LeadTone.Gone, Lead.tone("stopped"))
        assertEquals(LeadTone.Gone, Lead.tone("missing"))
        assertEquals("Needs you", LeadL.state("needs_you"))
        assertEquals("Gone", LeadL.state("missing"))
    }

    /** An Alma from before Lead answers 404 "Route not found": the switch
     *  says the computer's Alma needs updating instead of failing silently. */
    @Test fun oldServerSaysUpdate() {
        val m = LeadLinksModel("herdr:p1")
        kotlinx.coroutines.runBlocking { m.call { throw me.yetone.alma.networking.ApiError(404, "Route not found") } }
        assertEquals(LeadL.unsupported, m.error)
        kotlinx.coroutines.runBlocking { m.call { throw me.yetone.alma.networking.ApiError(409, "The chat is mid-turn") } }
        assertEquals("The chat is mid-turn", m.error)
    }

    @Test fun countsAndMeta() {
        val l = links(fixture)
        assertTrue(Lead.showsStrip(l))
        // The archived thread isn't counted.
        assertEquals("3 threads · 1 needs you", Lead.counts(l.children))
        assertEquals("1 thread", Lead.counts(l.children.filter { it.n == 1 }))
        assertEquals("Claude Code · Mac mini · Needs you · 3m", Lead.meta(l.children[1], now))
        assertEquals("Alma · Working · now", Lead.meta(l.children[0], now))
        assertEquals("pi · Done · 1d", Lead.meta(l.children[3], now))
        assertEquals("2h", Lead.ago(now - 7_200_000, now))
    }

    @Test fun banners() {
        val b = Lead.banners(links(fixture))
        assertEquals(
            listOf("Led by Parent", "Continued from Earlier", "Continued in Next · Claude Code on Mac mini"),
            b.map { it.text },
        )
        assertEquals("p1", b[0].open.pane)
        val local = Lead.banners(links("""{"etag":"e","ref":"alma:t","handoffTo":[{"ref":"alma:t9","agent":"alma","title":"","open":{"threadId":"t9"}}]}"""))
        assertEquals(listOf("Continued in Untitled · Alma"), local.map { it.text })
        assertTrue(Lead.banners(null).isEmpty())
    }

    @Test fun openTargets() {
        val known = setOf("a1b2c3d4e5f60718", "ffff000011112222")
        // This computer's chat, from the one on screen.
        assertEquals(LeadTarget("t2", null), Lead.target(LeadOpen(threadId = "t2"), null, known))
        // A herdr chat on a paired computer: its pushKey.
        assertEquals(
            LeadTarget("herdr:p9", "a1b2c3d4e5f60718"),
            Lead.target(LeadOpen(pane = "p9", computer = LeadComputer("a1b2c3d4e5f60718", "Mac mini")), null, known),
        )
        // Null computer from a chat served by another computer: that one.
        assertEquals(LeadTarget("herdr:p1", "ffff000011112222"), Lead.target(LeadOpen(pane = "p1"), "ffff000011112222", known))
        // A computer this phone isn't paired with, or nothing to open.
        assertNull(Lead.target(LeadOpen(pane = "p1", computer = LeadComputer("0000000000000000", "Elsewhere")), null, known))
        assertNull(Lead.target(LeadOpen(), null, known))
    }

    private fun child(ref: String, n: Int, state: String, updatedAt: Long = 0L, archived: Boolean = false) = LeadChild(
        ref = ref,
        n = n,
        agent = "claude",
        kind = "herdr",
        computer = null,
        title = "Thread $n",
        origin = "spawn",
        state = state,
        lastReply = null,
        updatedAt = updatedAt,
        archived = archived,
        open = LeadOpen(pane = ref),
    )

    @Test fun threadSortRunningFirst() {
        val children = listOf(
            child("herdr:p1", 1, "done", now + 100),
            child("herdr:p2", 2, "needs_you", now + 50),
            child("herdr:p3", 3, "working", now + 200),
            child("herdr:p4", 4, "error", now + 300),
            child("herdr:p5", 5, "starting", now + 10),
            child("herdr:p6", 6, "needs_you", now + 1),
            child("herdr:p7", 7, "idle", now + 400),
            child("herdr:p8", 8, "working", now + 20),
            child("herdr:p9", 9, "stopped", now + 500),
            child("herdr:p10", 10, "missing", now + 600),
            child("herdr:p11", 11, "future_state", now + 700),
        )
        // needs_you (6, 2) -> working/starting (8, 5, 3) -> error (4) -> finished/other (11, 10, 9, 7, 1)
        assertEquals(listOf(6, 2, 8, 5, 3, 4, 11, 10, 9, 7, 1), LeadThreadSort.Running.sort(children).map { it.n })
    }

    /** A thread at rest says where its work stands; one at work doesn't, and
     *  one whose pull request's CI still fails waits on the person. */
    @Test fun stands() {
        fun row(n: Int, state: String, phase: String?) = LeadJson.child(JsonValue.parse(
            """{"ref":"herdr:p$n","n":$n,"agent":"claude","state":"$state",${phase?.let { "\"phase\":\"$it\"," } ?: ""}
                "pr":{"number":7,"url":"https://github.com/acme/app/pull/7","state":"OPEN","checks":"failure"}}""",
        ))!!
        for ((state, phase, want, words) in listOf(
            listOf("done", null, "done", "Done"),
            listOf("done", "review", "review", "In review"),
            listOf("idle", "merging", "merging", "Merging"),
            listOf("done", "settled", "settled", "Settled"),
            listOf("idle", "ci_failed", "needs_you", "Needs you"),
            listOf("done", "of a newer Alma", "done", "Done"),
            listOf("working", "review", "working", "Working"),
            listOf("error", "ci_failed", "error", "Error"),
        )) {
            val c = row(1, state!!, phase)
            assertEquals("$state/$phase", want, c.stands)
            assertEquals("$state/$phase", want == "needs_you", c.ciFailed)
            assertEquals("Claude Code · $words", Lead.meta(c, now))
            assertEquals(7, c.pr?.number)
        }
        assertEquals(LeadTone.Review, Lead.tone("review"))
        assertEquals(LeadTone.Merging, Lead.tone("merging"))
        assertEquals(LeadTone.Settled, Lead.tone("settled"))

        fun rows(vararg kids: Pair<String, String?>) = kids.mapIndexed { i, k -> row(i + 1, k.first, k.second) }
        val all = rows("done" to "settled", "done" to "merging", "done" to null, "idle" to "review", "working" to null, "done" to "ci_failed")
        assertEquals(listOf(6, 5, 4, 3, 2, 1), LeadThreadSort.Running.sort(all).map { it.n })
        assertEquals("6 threads · 1 needs you", Lead.counts(all))
        assertEquals("3 threads · 2 in review", Lead.counts(rows("done" to "review", "idle" to "review", "done" to null)))
        // Something is still at work.
        assertEquals("2 threads", Lead.counts(rows("done" to "review", "working" to null)))
        assertNull(LeadJson.child(JsonValue.parse("""{"ref":"herdr:p1","state":"done","phase":null,"pr":null}"""))!!.pr)
    }

    @Test fun threadSortNewestAndOldest() {
        val children = listOf(
            child("herdr:p2", 2, "done", now + 500),
            child("herdr:p5", 5, "working", now + 100),
            child("herdr:p1", 1, "needs_you", now + 900),
            child("herdr:p4", 4, "starting", now + 200),
        )
        assertEquals(listOf(5, 4, 2, 1), LeadThreadSort.Newest.sort(children).map { it.n })
        assertEquals(listOf(1, 2, 4, 5), LeadThreadSort.Oldest.sort(children).map { it.n })
    }

    @Test fun threadSortRecentlyActive() {
        val children = listOf(
            child("herdr:p1", 1, "done", now + 900),
            child("herdr:p2", 2, "working", now + 500),
            child("herdr:p3", 3, "starting", now + 500),
            child("herdr:p4", 4, "needs_you", 0L),
        )
        // Higher updatedAt first; tie breaks by higher n; missing updatedAt (0L) last.
        assertEquals(listOf(1, 3, 2, 4), LeadThreadSort.Recent.sort(children).map { it.n })
    }

    @Test fun threadSortTieBreakersAndLinksHelpers() {
        val ties = listOf(
            child("herdr:b", 0, "working", now),
            child("herdr:a", 0, "working", now),
            child("herdr:c", 0, "working", now + 100),
        )
        assertEquals(listOf("herdr:c", "herdr:a", "herdr:b"), LeadThreadSort.Newest.sort(ties).map { it.ref })
        assertEquals(listOf("herdr:a", "herdr:b", "herdr:c"), LeadThreadSort.Oldest.sort(ties).map { it.ref })
        assertEquals(listOf("herdr:c", "herdr:a", "herdr:b"), LeadThreadSort.Running.sort(ties).map { it.ref })
        assertEquals(listOf("herdr:c", "herdr:a", "herdr:b"), LeadThreadSort.Recent.sort(ties).map { it.ref })

        val l = links(fixture)
        // Fixture shown: n=1 (working, now-30s), n=2 (needs_you, now-180s), n=4 (done, now-90000s); archived: n=3.
        assertEquals(listOf(2, 1, 4), l.shown(LeadThreadSort.Running).map { it.n })
        assertEquals(listOf(4, 2, 1), l.shown(LeadThreadSort.Newest).map { it.n })
        assertEquals(listOf(1, 2, 4), l.shown(LeadThreadSort.Oldest).map { it.n })
        assertEquals(listOf(1, 2, 4), l.shown(LeadThreadSort.Recent).map { it.n })
        assertEquals(listOf(3), l.archived(LeadThreadSort.Newest).map { it.n })
    }

    @Test fun threadSortPersistenceAndLocalization() {
        val prevReader = LeadPrefs.reader
        val prevWriter = LeadPrefs.writer
        val store = mutableMapOf<String, String>()
        try {
            LeadPrefs.reader = { store[it] }
            LeadPrefs.writer = { k, v -> if (v == null) store.remove(k) else store[k] = v }

            LeadPrefs.reload()
            assertEquals(LeadThreadSort.Running, LeadPrefs.sort)
            for (mode in LeadThreadSort.entries) {
                LeadPrefs.updateSort(mode)
                assertEquals(mode.raw, store[LeadThreadSort.DEFAULTS_KEY])
                LeadPrefs.reload()
                assertEquals(mode, LeadPrefs.sort)
            }
            store[LeadThreadSort.DEFAULTS_KEY] = "unknown_future_mode"
            LeadPrefs.reload()
            assertEquals(LeadThreadSort.Default, LeadPrefs.sort)
        } finally {
            LeadPrefs.reader = prevReader
            LeadPrefs.writer = prevWriter
            LeadPrefs.reload()
        }

        // English (from @Before)
        assertEquals("Running First", LeadThreadSort.Running.title)
        assertEquals("Newest First", LeadThreadSort.Newest.title)
        assertEquals("Oldest First", LeadThreadSort.Oldest.title)
        assertEquals("Recently Active", LeadThreadSort.Recent.title)

        // Chinese
        Locale.setDefault(Locale.SIMPLIFIED_CHINESE)
        assertEquals("运行中优先", LeadThreadSort.Running.title)
        assertEquals("最新创建", LeadThreadSort.Newest.title)
        assertEquals("最早创建", LeadThreadSort.Oldest.title)
        assertEquals("最近活跃", LeadThreadSort.Recent.title)

        // Japanese
        Locale.setDefault(Locale.JAPAN)
        assertEquals("実行中を先に", LeadThreadSort.Running.title)
        assertEquals("新しい順", LeadThreadSort.Newest.title)
        assertEquals("古い順", LeadThreadSort.Oldest.title)
        assertEquals("最近の更新順", LeadThreadSort.Recent.title)
    }

    // ---- The thread's ask ----

    private fun ask(json: String): LeadAsk = LeadJson.ask(JsonValue.parse(json))!!

    private val twoQuestions = """
    {"id":"q1","source":"question","title":"","detail":"","code":"","questions":[
      {"header":"Key","question":"Which key?","multi":false,"custom":true,"options":[
        {"label":"The old one (Recommended)","description":"Trusted."},{"label":"A new one","description":""}]},
      {"header":"","question":"Which platforms?","multi":true,"custom":true,"options":[
        {"label":"iPhone","description":""},{"label":"iPad","description":"","checked":true}]}]}
    """

    private val approval = """
    {"id":"a1","source":"approval","title":"Allow Bash Command?","detail":"","code":"rm -rf\n  build","danger":true,"questions":[
      {"header":"","question":"","multi":false,"custom":false,"options":[
        {"label":"Allow","description":"","kind":"allow_once"},{"label":"Allow in This Chat","description":"","kind":"allow_always"},
        {"label":"Deny","description":"","kind":"deny"}]}]}
    """

    @Test fun decodesAsk() {
        val a = ask(twoQuestions)
        assertEquals(LeadAsk.Source.Question, a.source)
        assertFalse("two questions wait for Submit", a.atOnce)
        assertEquals("Which key?", a.line)
        val first = a.questions[0].options[0]
        assertTrue(first.recommended)
        assertEquals("The old one", first.title)
        assertTrue(a.questions[1].options[1].checked)

        val ok = ask(approval)
        assertTrue(ok.danger)
        assertTrue(ok.atOnce)
        assertEquals("Allow Bash Command? · rm -rf build", ok.line)
        assertEquals(listOf(LeadAsk.Kind.AllowOnce, LeadAsk.Kind.AllowAlways, LeadAsk.Kind.Deny), ok.questions[0].options.map { it.kind })
        assertEquals(listOf("Allow", "Allow in Chat", "Deny"), ok.questions[0].options.map { it.title })
        Locale.setDefault(Locale.SIMPLIFIED_CHINESE)
        assertEquals(listOf("允许", "本对话允许", "拒绝"), ok.questions[0].options.map { it.title })
    }

    /** An Alma from before the ask, and anything that can't be answered: none. */
    @Test fun noAsk() {
        assertTrue(links(fixture).children.all { it.ask == null })
        for (j in listOf("null", """{"id":"x","source":"question","questions":[]}""", """{"id":"","questions":[{"question":"?"}]}"""))
            assertNull(j, LeadJson.ask(JsonValue.parse(j)))
    }

    @Test fun draftOfTwoQuestions() {
        val a = ask(twoQuestions)
        var d = LeadAskDraft.of(a)
        assertTrue("what is ticked on the screen starts ticked", d.picked(2, 1))
        assertNull("the first has no answer", d.answers(a))
        d = d.pick(1, 0, false).pick(2, 0, false).pick(1, 1, true)
        assertEquals(listOf(LeadAskAnswer(listOf(2)), LeadAskAnswer(listOf(1, 2))), d.answers(a))
        // Own words are the answer where one is wanted, and go with the rest
        // where several are.
        d = d.write(" both ", 0, false).write("Vision", 1, true)
        assertEquals(listOf(LeadAskAnswer(emptyList(), "both"), LeadAskAnswer(listOf(1, 2), "Vision")), d.answers(a))
        d = d.pick(1, 0, false)
        assertEquals("", d.text(0))
        // Nothing ticked is no answer to a question asked in a chat.
        d = d.write("", 1, true).pick(1, 1, true).pick(2, 1, true)
        assertNull(d.answers(a))
    }

    @Test fun draftOfAScreenWithBoxes() {
        val a = ask("""{"id":"s1","source":"screen","questions":[{"question":"Which?","multi":true,"custom":false,"options":[{"label":"A"},{"label":"B"}]}]}""")
        assertEquals("none ticked is an answer on a screen", listOf(LeadAskAnswer(emptyList(), "")), LeadAskDraft.of(a).answers(a))
    }

    private class Asked(val method: String, val path: String, val body: JsonValue?)

    private class Server(var status: Int = 200, var json: String = "{}") : Backend {
        val calls = mutableListOf<Asked>()
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            calls += Asked(method, path, body?.let { JsonValue.parse(String(it)) })
            return HttpResponse(status, mapOf("content-type" to "application/json"), json.toByteArray())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")
        override suspend fun socket(path: String): BackendSocket = throw IllegalStateException("offline")
        override suspend fun shutdown() {}
    }

    private val pr = """{"number":7,"url":"https://github.com/a/b/pull/7","title":"Fix","state":"OPEN","draft":false,"branch":"x","base":"main","checks":"failure"}"""

    // (X: @T_t__biu) Delete, from an Alma that has it.
    @Test fun deletesAThread() = runBlocking {
        assertFalse(LeadJson.child(JsonValue.parse("""{"ref":"herdr:p1"}"""))!!.deletable)
        assertTrue(LeadJson.child(JsonValue.parse("""{"ref":"herdr:p1","deletable":true}"""))!!.deletable)
        val s = Server(json = """{"ok":true}""")
        LeadApi(s).delete("alma:c1", "herdr:p1")
        assertEquals("/api/lead/delete", s.calls.last().path)
        assertEquals("alma:c1", s.calls.last().body?.get("lead")?.string)
        assertEquals("herdr:p1", s.calls.last().body?.get("child")?.string)
    }

    @Test fun detailAndAnswerRequests() = runBlocking {
        val s = Server(json = """{"child":{"ref":"herdr:p1","n":1,"agent":"claude","state":"needs_you","ask":$approval},"says":" Done. ","pr":$pr}""")
        val api = LeadApi(s)
        val d = api.detail("alma:c1", "herdr:a1b2c3d4e5f60718/w2:p7")
        assertEquals("Done.", d.says)
        assertEquals(7, d.pr?.number)
        assertEquals("a1", d.child.ask?.id)
        assertEquals("GET", s.calls.last().method)
        assertEquals("lead=alma:c1&child=herdr:a1b2c3d4e5f60718/w2:p7", java.net.URLDecoder.decode(s.calls.last().path.substringAfter("?"), "UTF-8"))

        s.json = """{"ref":"herdr:p1","n":1,"agent":"claude","state":"working"}"""
        val row = api.answer("alma:c1", "herdr:p1", "a1", listOf(LeadAskAnswer(listOf(2)), LeadAskAnswer(text = "x")))
        assertEquals("working", row.state)
        assertEquals("/api/lead/answer", s.calls.last().path)
        assertEquals(
            JsonValue.parse("""{"lead":"alma:c1","child":"herdr:p1","ask":"a1","answers":[{"selected":[2]},{"selected":[],"text":"x"}]}"""),
            s.calls.last().body,
        )
    }

    /** What the page does with an answer: the row it gave shows at once and
     *  the question goes; a refused one stays, with why. */
    @Test fun answersFromThePage() = runBlocking {
        val asking = """{"ref":"herdr:p1","n":1,"agent":"claude","state":"needs_you","ask":$approval}"""
        val list = LeadLinksModel("alma:c1")
        list.apply(links("""{"etag":"1","ref":"alma:c1","children":[$asking]}"""))
        val row = list.links!!.children[0]
        assertEquals("a1", list.ask(row)?.id)

        val s = Server(409, """{"error":"it no longer waits for this answer"}""")
        val page = LeadDetailModel("herdr:p1")
        val a = row.ask!!
        assertFalse(page.answer(a, listOf(LeadAskAnswer(listOf(1))), 1, LeadApi(s), list))
        assertEquals("The question has changed. Nothing was sent.", page.failure)
        assertNull(page.sending)
        s.status = 502; s.json = """{"error":"herdr did not answer"}"""
        assertFalse(page.answer(a, listOf(LeadAskAnswer(listOf(1))), 1, LeadApi(s), list))
        assertEquals("Not sent: herdr did not answer", page.failure)
        assertEquals("a1", list.ask(row)?.id)

        // The thread still reads as asking it: hidden all the same.
        s.status = 200; s.json = asking
        assertTrue(page.answer(a, listOf(LeadAskAnswer(listOf(1))), 1, LeadApi(s), list))
        assertNull(page.failure)
        assertNull(list.ask(list.links!!.children[0]))
        // The next question shows.
        list.take(LeadJson.child(JsonValue.parse("""{"ref":"herdr:p1","n":1,"state":"needs_you","ask":{"id":"a2","questions":[{"question":"?"}]}}"""))!!)
        assertEquals("a2", list.ask(list.links!!.children[0])?.id)
    }

    /** Alma from before this has no such route; a thread that left the lead
     *  is a 404 too, in the lead's own words. */
    @Test fun detailEnds() = runBlocking {
        for ((json, end) in listOf(
            """{"error":{"message":"Route not found"}}""" to LeadDetailModel.End.Unsupported,
            """{"error":"no such thread"}""" to LeadDetailModel.End.Gone,
        )) {
            val page = LeadDetailModel("herdr:p1")
            page.run(LeadApi(Server(404, json)), LeadLinksModel("alma:c1"))
            assertEquals(end, page.end)
        }
    }

    @Test fun linksTakeARow() {
        val l = links(fixture)
        val row = LeadJson.child(JsonValue.parse("""{"ref":"alma:t2","n":1,"agent":"alma","title":"Copy","state":"done"}"""))!!
        val after = l.with(row)
        assertEquals("done", after.children[0].state)
        assertEquals(l.children.size, after.children.size)
        assertEquals("a row not there adds none", l, l.with(row.copy(ref = "herdr:gone")))
    }
}
