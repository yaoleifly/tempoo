package me.yetone.alma.agents

import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AgentSwarmTest {
    private fun snap(json: String): SwarmSnap = (Swarm.decode(JsonValue.parse(json)) as SwarmReply.Full).snap

    private val base = """
    {"etag":"e1","total":5,
     "swarm":{"id":"s1","title":"","createdAt":"2026-11-25T10:00:00Z","done":null,"counts":{"working":1,"waiting":2}},
     "members":[
       {"name":"coordinator","role":"coordinator","state":"waiting"},
       {"name":"api","parent":"coordinator","state":"working","done":false},
       {"name":"api-h1","parent":"api","state":"blocked"},
       {"name":"web","parent":"coordinator","state":"waiting","done":true,"group":"app"},
       {"name":"old","parent":"coordinator","state":"killed"},
       {"name":"loose","state":"waiting"}
     ],
     "posts":[
       {"seq":2,"agent":"you","text":"hi","to":[]},
       {"seq":3,"agent":"coordinator","text":"@you one","to":["you"]},
       {"seq":4,"agent":"api","text":"@coordinator two","to":["coordinator"]},
       {"seq":5,"agent":"coordinator","text":"@you three","to":["you"],"channel":"ops"}
     ],
     "channels":["main",{"name":"ops"},{"name":"gone","archived":true}],
     "plan":{"goal":{"title":"Goal title","line":"A line"},"tasks":{"api":"Build it"},
       "threads":[{"id":"t1","title":"Server","tasks":["@API","api-h1"]},{"id":"t2","title":"App","tasks":["app"]}]}
    }
    """

    @Test fun decodesReplies() {
        assertEquals(SwarmReply.None, Swarm.decode(JsonValue.parse("""{"swarm":null}""")))
        assertEquals(SwarmReply.Unchanged, Swarm.decode(JsonValue.parse("""{"unchanged":true,"etag":"x"}""")))
        assertNull(Swarm.decode(JsonValue.parse("[1]")))
        val s = snap(base)
        assertEquals("s1", s.swarm.id)
        assertEquals(1, s.swarm.count("working"))
        assertEquals(6, s.members.size)
        assertEquals(listOf("main", "ops", "gone"), s.channels.map { it.name })
        assertTrue(s.channels[2].archived)
        assertEquals("ops", s.posts.last().channelName)
        assertEquals("main", s.posts.first().channelName)
        assertEquals("Goal title", s.title)
        assertEquals("Build it", s.plan?.tasks?.get("api"))
    }

    @Test fun lenientOnMissingFields() {
        val s = snap("""{"swarm":{"id":"x"},"members":[{"name":"a"},{"state":"working"}],"posts":[{"text":"no seq"},{"seq":1}]}""")
        assertEquals(1, s.members.size)
        assertEquals("waiting", s.members[0].state)
        assertEquals(1, s.posts.size)
        assertEquals("Swarm", s.title)
    }

    @Test fun workersAndNeedsYou() {
        val s = snap(base)
        assertEquals(listOf("api", "api-h1", "web", "loose"), s.workers.map { it.name })
        assertEquals(1, s.doneWorkers)
        assertEquals(2, s.mentions) // after the person's own post
        assertEquals(1, s.blocked)
    }

    @Test fun theServerSaysWhichQuestionsAreOpen() {
        fun asks(list: String) = snap(base.replace("\"done\":null,", "\"done\":null,\"asks\":$list,"))
        assertEquals(0, asks("[]").mentions) // named twice, both answered in the chat
        assertEquals(1, asks("[5]").mentions)
    }

    @Test fun tree() {
        val rows = Swarm.tree(snap(base)).map { it.first.name to it.second }
        assertEquals(
            listOf("coordinator" to 0, "api" to 0, "api-h1" to 1, "web" to 0, "loose" to 0, "old" to 0),
            rows,
        )
    }

    @Test fun sections() {
        val secs = Swarm.sections(snap(base))
        assertEquals(listOf("Server", "App", SwarmL.other), secs.map { it.title })
        assertEquals(listOf("api", "api-h1"), secs[0].members.map { it.name })
        assertEquals(listOf("web"), secs[1].members.map { it.name })
        assertEquals(listOf("loose"), secs[2].members.map { it.name })
    }

    @Test fun runs() {
        val r = Swarm.runs("[done] @you see #12 and @api-h1, mail a@b")
        assertEquals(
            listOf(
                Swarm.Tok.You to "@you", Swarm.Tok.Text to " see ", Swarm.Tok.Ref to "#12",
                Swarm.Tok.Text to " and ", Swarm.Tok.Mention to "@api-h1", Swarm.Tok.Text to ", mail a",
                Swarm.Tok.Mention to "@b",
            ),
            r,
        )
    }

    @Test fun arrivals() {
        val m = AgentSwarmModel("p")
        val s = snap(base)
        m.apply(s, now = 1_000)
        assertTrue(m.arrived.isEmpty())
        val more = s.copy(posts = s.posts + s.posts.last().copy(seq = 6))
        m.apply(more, now = 2_000)
        assertEquals(setOf(6), m.arrived.keys)
        m.apply(more, now = 6_000)
        assertTrue(m.arrived.isEmpty())
    }

    @Test fun edgesFromPosts() {
        val e = swarmEdges(snap(base).copy(edges = emptyList()), upTo = 4)
        assertEquals(listOf("coordinator>you:1", "api>coordinator:1"), e.map { "${it.from}>${it.to}:${it.count}" })
    }

    @Test fun layout() {
        val n = swarmLayout(snap(base), 400f, 400f)
        val c = n.first { it.name == "coordinator" }
        assertEquals(200f, c.x, 0.01f)
        assertTrue(n.any { it.name == Swarm.YOU })
        val h1 = n.first { it.name == "api-h1" }
        assertEquals(14f, h1.r, 0f)
        assertTrue(n.none { it.name == "old" })
    }

    @Test fun layoutStaysOnThePage() {
        for ((w, h) in listOf(400f to 400f, 393f to 560f, 360f to 480f, 900f to 640f)) {
            val s = snap(base)
            val nodes = swarmLayout(s, w, h)
            for (n in nodes) {
                assertTrue("${n.name} at $w x $h", n.x - n.r >= 0 && n.x + n.r <= w)
                assertTrue("${n.name} at $w x $h", n.y - n.r >= 0 && n.y + n.r <= h)
            }
            val labels = swarmLabels(nodes, swarmEdges(s, null), w, h) { androidx.compose.ui.geometry.Size(it.length * 7f, 15f) }
            assertEquals(nodes.map { it.name }.toSet(), labels.keys)
            for ((name, l) in labels) {
                assertTrue("$name at $w x $h", l.at.left >= 0 && l.at.right <= w && l.at.top >= 0 && l.at.bottom <= h)
                for (n in nodes) if (n.name != name) {
                    val x = n.x.coerceIn(l.at.left, l.at.right) - n.x
                    val y = n.y.coerceIn(l.at.top, l.at.bottom) - n.y
                    assertTrue("$name over ${n.name}", x * x + y * y > n.r * n.r)
                }
            }
        }
    }

    @Test fun standings() {
        val by = snap(base).members.associateBy { it.name }
        assertEquals("working", Swarm.standing(by["api"]!!))
        assertEquals("blocked", Swarm.standing(by["api-h1"]!!))
        assertEquals("done", Swarm.standing(by["web"]!!))
        assertEquals("waiting", Swarm.standing(by["loose"]!!))
        assertEquals("working", Swarm.standing(by["loose"]!!.copy(state = "starting")))
        assertEquals("waiting", Swarm.standing(by["loose"]!!.copy(state = "something new")))
    }

    @Test fun grouped() {
        val t = java.time.Instant.parse("2026-12-28T10:00:00Z")
        val a = snap(base).posts.first().copy(agent = "api", kind = null, channel = null, time = t)
        val b = a.copy(seq = 9, time = t.plusSeconds(60))
        assertTrue(Swarm.grouped(a, b))
        assertTrue(Swarm.grouped(a.copy(kind = "brief"), b.copy(kind = "brief")))
        assertEquals(false, Swarm.grouped(a, b.copy(agent = "web")))
        assertEquals(false, Swarm.grouped(a, b.copy(channel = "ops")))
        assertEquals(false, Swarm.grouped(a, b.copy(kind = "done")))
        assertEquals(false, Swarm.grouped(a.copy(kind = "done"), b.copy(kind = "done")))
        assertEquals(false, Swarm.grouped(a, b.copy(time = t.plusSeconds(180))))
        assertEquals(false, Swarm.grouped(a, b.copy(time = null)))
    }

    @Test fun longPosts() {
        assertEquals(false, Swarm.isLong("short", 300f, 15f))
        assertEquals(false, Swarm.isLong(List(9) { "a line" }.joinToString("\n"), 300f, 15f))
        assertTrue(Swarm.isLong(List(10) { "a line" }.joinToString("\n"), 300f, 15f))
        // 40 columns at 300 wide: a wide character takes two.
        assertEquals(false, Swarm.isLong("a".repeat(360), 300f, 15f))
        assertTrue(Swarm.isLong("字".repeat(200), 300f, 15f))
    }
}
