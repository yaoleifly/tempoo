package me.yetone.alma.agents

import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Test

/** The Agents list sorts like a to-do of attention: Needs You, then the
 *  agents at work, then the rest. */
class AgentAttentionTest {
    private data class S(val tab: String, val ws: String, val agent: String?, val status: String)

    private fun snapshot(statuses: List<S>): HerdrSnapshot {
        val tabs = statuses.map { JsonValue.of("tab_id" to it.tab, "workspace_id" to it.ws) }
        val panes = statuses.map {
            val p = mutableListOf<Pair<String, Any?>>("pane_id" to "p" + it.tab, "workspace_id" to it.ws, "tab_id" to it.tab, "agent_status" to it.status)
            if (it.agent != null) p += "agent" to it.agent
            JsonValue.of(*p.toTypedArray())
        }
        return HerdrSnapshot.from(
            JsonValue.of(
                "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w1", "label" to "alma"), JsonValue.of("workspace_id" to "w2", "label" to "herdr"))),
                "tabs" to JsonValue.Arr(tabs), "panes" to JsonValue.Arr(panes),
            ),
        )
    }

    @Test fun splitsByAttention() {
        val snap = snapshot(
            listOf(
                S("t1", "w1", "claude", "blocked"),
                S("t2", "w1", "codex", "working"),
                S("t3", "w1", "claude", "idle"),
                S("t4", "w2", null, "working"), // a busy shell is no agent
                S("t5", "w2", "pi", "working"),
            ),
        )
        val urgent = snap.panes.filter { it.agentStatus == AgentStatus.Blocked }
        val (working, settled) = AgentAttention.split(snap, snap.workspaces, AgentSort.Herdr, urgent, null)
        assertEquals(listOf("t2", "t5"), working.map { it.id })
        assertEquals(listOf("t3", "t4"), settled.map { it.id })
    }

    /** The one pass split makes says the same of every tab as asking for each. */
    @Test fun splitAgreesWithIsWorking() {
        val statuses = listOf("working", "blocked", "idle", "done")
        val snap = snapshot((0 until 60).map { S("t$it", if (it % 2 == 0) "w1" else "w2", if (it % 5 == 0) null else "claude", statuses[it % 4]) })
        val under = mapOf("t4" to "t2", "t8" to "t3", "t9" to "t3")
        val leads = setOf("pt1", "pt6", "pt7") // one of them blocked
        val (working, settled) = AgentAttention.split(snap, snap.workspaces, AgentSort.Herdr, emptyList(), null, emptySet(), under, leads)
        assertEquals(snap.tabs.map { it.id }.toSet() - under.keys, (working + settled).map { it.id }.toSet())
        for (t in working) assertEquals(t.id, true, AgentAttention.isWorking(t, snap, under, leads))
        for (t in settled) assertEquals(t.id, false, AgentAttention.isWorking(t, snap, under, leads))
        assertEquals(listOf("t2", "t3", "t6", "t7"), working.map { it.id }.filter { it in setOf("t2", "t3", "t6", "t7", "t1") }.sorted())
    }

    @Test fun theOpenTabStaysWhereItWasOpened() {
        val snap = snapshot(listOf(S("t2", "w1", "codex", "done"), S("t3", "w1", "claude", "working")))
        val a = AgentAttention.split(snap, snap.workspaces, AgentSort.Herdr, emptyList(), "t2" to true)
        assertEquals(listOf("t2", "t3"), a.first.map { it.id })
        assertEquals(emptyList<String>(), a.second.map { it.id })
        val b = AgentAttention.split(snap, snap.workspaces, AgentSort.Herdr, emptyList(), "t3" to false)
        assertEquals(emptyList<String>(), b.first.map { it.id })
        assertEquals(listOf("t2", "t3"), b.second.map { it.id })
    }

    @Test fun pinnedChatsLeaveWorkingAndSettled() {
        val snap = snapshot(listOf(S("t1", "w1", "codex", "working"), S("t2", "w1", "claude", "idle"), S("t3", "w2", "claude", "idle")))
        val (working, settled) = AgentAttention.split(snap, snap.workspaces, AgentSort.Herdr, emptyList(), null, setOf("t1", "t3"))
        assertEquals(emptyList<String>(), working.map { it.id })
        assertEquals(listOf("t2"), settled.map { it.id })
    }

    @Test fun needsYouIsOneRowPerTab() {
        val snap = HerdrSnapshot.from(
            JsonValue.of(
                "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w1", "label" to "alma"))),
                "tabs" to JsonValue.Arr(listOf(JsonValue.of("tab_id" to "t1", "workspace_id" to "w1"), JsonValue.of("tab_id" to "t2", "workspace_id" to "w1"))),
                "panes" to JsonValue.Arr(
                    listOf(
                        JsonValue.of("pane_id" to "a", "workspace_id" to "w1", "tab_id" to "t1", "agent" to "claude", "agent_status" to "done"),
                        JsonValue.of("pane_id" to "b", "workspace_id" to "w1", "tab_id" to "t2", "agent" to "codex", "agent_status" to "blocked"),
                        JsonValue.of("pane_id" to "c", "workspace_id" to "w1", "tab_id" to "t1", "agent" to "claude", "agent_status" to "blocked"),
                    ),
                ),
            ),
        )
        val urgent = listOf("c", "b", "a").mapNotNull { snap.pane(it) }
        val rows = AgentAttention.needsYou(snap, urgent)
        assertEquals(listOf("t1", "t2"), rows.map { it.first.id })
        assertEquals(listOf("c", "b"), rows.map { it.second.id })
        val (working, settled) = AgentAttention.split(snap, snap.workspaces, AgentSort.Herdr, urgent, null)
        assertEquals(emptyList<String>(), (working + settled).map { it.id })
    }

    /** A swarm's workers run in tabs of their own: each is listed under its
     *  coordinator's row, not again beside it, and the row goes where the
     *  most urgent of them would (X: Miaouqb5l). A worker whose coordinator
     *  is gone is a chat of its own. */
    @Test fun swarmWorkersGoWithTheirCoordinator() {
        val tabs = listOf("c", "w1", "w2", "w3", "x", "o")
        val paneTabs = listOf("pc" to "c", "pc2" to "c", "p1" to "w1", "p2" to "w2", "p3" to "w3", "px" to "x", "po" to "o")
        fun snap(worker: String) = HerdrSnapshot.from(
            JsonValue.of(
                "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w1", "label" to "alma"))),
                "tabs" to JsonValue.Arr(tabs.map { JsonValue.of("tab_id" to it, "workspace_id" to "w1") }),
                "panes" to JsonValue.Arr(
                    paneTabs.map { (p, t) ->
                        JsonValue.of("pane_id" to p, "workspace_id" to "w1", "tab_id" to t, "agent" to "claude", "agent_status" to if (p == "p2") worker else "idle")
                    },
                ),
            ),
        )
        val teams = listOf(
            AgentSwarmTeam.from(JsonValue.of("coordinatorPane" to "pc", "panes" to JsonValue.Arr(listOf("pc", "pc2", "p1", "p2", "p3", "gone").map { JsonValue.Str(it) })))!!,
            AgentSwarmTeam("gone", listOf("po")),
        )
        val working = snap("working")
        val under = AgentSwarmTeam.under(working, teams)
        assertEquals(mapOf("w1" to "c", "w2" to "c", "w3" to "c"), under)
        assertEquals(listOf("w1", "w2", "w3"), AgentAttention.workers(working.tab("c")!!, working, under).map { it.id })
        var split = AgentAttention.split(working, working.workspaces, AgentSort.Herdr, emptyList(), null, under = under)
        assertEquals(listOf("c"), split.first.map { it.id })
        assertEquals(listOf("x", "o"), split.second.map { it.id })

        val asking = snap("blocked")
        val urgent = asking.panes.filter { it.agentStatus == AgentStatus.Blocked }
        val needs = AgentAttention.needsYou(asking, urgent, under)
        assertEquals(listOf("c" to "p2"), needs.map { it.first.id to it.second.id })
        split = AgentAttention.split(asking, asking.workspaces, AgentSort.Herdr, urgent, null, under = under)
        assertEquals(listOf("x", "o"), (split.first + split.second).map { it.id })
        assertEquals(null, AgentAttention.pinned(AgentRoute.pane("p2"), asking, urgent, under))
        assertEquals("c" to true, AgentAttention.pinned(AgentRoute.pane("p2"), working, emptyList(), under))

        // A worker that leads a swarm of its own: its workers go to the top.
        assertEquals("c", AgentSwarmTeam.under(working, teams + AgentSwarmTeam("p1", listOf("px")))["x"])
    }

    /** A legion commander's herdr members on this computer go under it, from
     *  GET /api/lead/all (Discord: 毛丁); Alma threads and another computer's
     *  panes do not. */
    @Test
    fun leadTeams() {
        fun arr(vararg v: String) = JsonValue.Arr(v.map { JsonValue.Str(it) })
        val leads = JsonValue.Arr(
            listOf(
                JsonValue.of("ref" to "herdr:pc", "children" to arr("herdr:p1", "alma:T9", "herdr:m2/p3", "herdr:pc", "herdr:p2")),
                JsonValue.of("ref" to "alma:T1", "children" to arr("herdr:po")),
                JsonValue.of("ref" to "herdr:m2/p5", "children" to arr("herdr:m2/p6")),
                JsonValue.of("ref" to "herdr:lonely"),
            ),
        )
        assertEquals(listOf(AgentSwarmTeam("pc", listOf("p1", "p2"))), AgentSwarmTeam.leadTeams(leads))
        assertEquals(emptyList<AgentSwarmTeam>(), AgentSwarmTeam.leadTeams(null))
    }

    /** An Alma chat's soldiers go under a row that names it; it has none of
     *  its own in the agents list (Discord: jym). */
    @Test
    fun anAlmaChatsAgentsStandTogether() {
        fun lead(ref: String, title: String, vararg v: String) = JsonValue.of("ref" to ref, "title" to title, "children" to JsonValue.Arr(v.map { JsonValue.Str(it) }))
        val leads = AgentAlmaLead.all(
            JsonValue.Arr(
                listOf(
                    lead("alma:T2", "Second", "herdr:p3", "herdr:p4"),
                    lead("alma:T1", " First ", "herdr:p1", "alma:T9", "herdr:m2/p3", "herdr:p3"),
                    lead("alma:T3", "", "herdr:p5", "herdr:p6"),
                    lead("alma:T4", "Only chats", "alma:T5"),
                    lead("herdr:pc", "A herdr chat", "herdr:p1"),
                ),
            ),
        )
        assertEquals(listOf(AgentAlmaLead("T1", "First", listOf("p1", "p3")), AgentAlmaLead("T2", "Second", listOf("p3", "p4"))), leads)
        assertEquals(emptyList<AgentAlmaLead>(), AgentAlmaLead.all(null))

        val status = mapOf(1 to "working", 2 to "idle", 3 to "idle", 4 to "blocked")
        val s = HerdrSnapshot.from(
            JsonValue.of(
                "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w", "label" to "alma"))),
                "tabs" to JsonValue.Arr(status.keys.map { JsonValue.of("tab_id" to "t$it", "workspace_id" to "w") }),
                "panes" to JsonValue.Arr(status.map { (i, st) -> JsonValue.of("pane_id" to "p$i", "workspace_id" to "w", "tab_id" to "t$i", "agent" to "claude", "agent_status" to st) }),
            ),
        )
        // p3 is the first lead's; the second is left with one chat, no row.
        val over = AgentAlmaLead.over(s, leads, emptyMap())
        assertEquals(mapOf("t1" to "T1", "t3" to "T1"), over.mapValues { it.value.id })
        // A chat already under another's row stays there.
        assertEquals(mapOf("t3" to "T2", "t4" to "T2"), AgentAlmaLead.over(s, leads, mapOf("t1" to "x")).mapValues { it.value.id })

        val tabs = (1..4).mapNotNull { s.tab("t$it") }
        fun rows(over: Map<String, AgentAlmaLead>, folded: Boolean, openTab: String? = null) = LeadRows(s, over, openTab) { folded }.lines(tabs, "").map {
            when (it) {
                is TreeLine.Lead -> "${it.lead.id} ${it.count} ${it.open} ${it.working}"
                is TreeLine.Chat -> "${it.tab.id} ${it.depth}"
                is TreeLine.Folder -> "folder"
            }
        }
        assertEquals(listOf("t1 0", "t2 0", "t3 0", "t4 0"), rows(emptyMap(), folded = true))
        assertEquals(listOf("T1 2 true false", "t1 1", "t3 1", "t2 0", "t4 0"), rows(over, folded = false))
        assertEquals(listOf("T1 2 false true", "t2 0", "t4 0"), rows(over, folded = true))
        // The open chat, and one waiting on you, stay in sight.
        assertEquals(listOf("T1 2 false true", "t3 1", "t2 0", "t4 0"), rows(over, folded = true, openTab = "t3"))
        val asking = AgentAlmaLead.over(s, listOf(AgentAlmaLead("T2", "Second", listOf("p3", "p4"))), emptyMap())
        assertEquals(listOf("t1 0", "t2 0", "T2 2 false false", "t4 1"), rows(asking, folded = true))
    }

    /** One lead's chats in two sections or folders: a row in each, and no
     *  two items of the list with one key, which ended the app. */
    @Test
    fun aLeadInTwoPlacesHasTwoRows() {
        val s = HerdrSnapshot.from(
            JsonValue.of(
                "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w", "label" to "alma"))),
                "tabs" to JsonValue.Arr((1..4).map { JsonValue.of("tab_id" to "t$it", "workspace_id" to "w") }),
                "panes" to JsonValue.Arr((1..4).map { JsonValue.of("pane_id" to "p$it", "workspace_id" to "w", "tab_id" to "t$it", "agent" to "claude") }),
            ),
        )
        val leads = LeadRows(s, AgentAlmaLead.over(s, listOf(AgentAlmaLead("T", "Lead", listOf("p1", "p2", "p3", "p4"))), emptyMap()), null) { false }
        val rows = listOf("t1" to "/code/alma", "t2" to "/code/magpie", "t3" to "/code/alma", "t4" to "/code/magpie").map { (id, at) -> FolderTree.Row(id, at, "") }
        val lines = treeLines(FolderTree.of(rows, emptyList(), false), emptySet(), s, leads)
        val keys = lines.filterIsInstance<TreeLine.Lead>().map { it.key }
        assertEquals(2, keys.size)
        assertEquals(2, keys.toSet().size)
        val sections = listOf("today" to "t1", "yesterday" to "t2").flatMap { (at, id) -> leads.lines(listOfNotNull(s.tab(id)), at) }
        assertEquals(2, sections.filterIsInstance<TreeLine.Lead>().map { it.key }.toSet().size)
    }

    @Test
    fun aLeadFoldedByHandIsRemembered() {
        val folds = mapOf("T1" to true, "studio/T2" to false)
        assertEquals(folds, AgentAlmaLead.decodeFolds(AgentAlmaLead.encodeFolds(folds)))
        assertEquals(emptyMap<String, Boolean>(), AgentAlmaLead.decodeFolds(null))
        assertEquals(null, AgentAlmaLead.encodeFolds(emptyMap()))
    }

    @Test fun herdrLeadWithWorkingChildrenStaysWorking() {
        val snap = HerdrSnapshot.from(
            JsonValue.of(
                "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w1", "label" to "alma"))),
                "tabs" to JsonValue.Arr(
                    listOf("t-lead", "t-sleep", "t-shell", "t-idle").map { JsonValue.of("tab_id" to it, "workspace_id" to "w1") },
                ),
                "panes" to JsonValue.Arr(
                    listOf(
                        JsonValue.of("pane_id" to "p-lead", "workspace_id" to "w1", "tab_id" to "t-lead", "agent" to "claude", "agent_status" to "done"),
                        JsonValue.of("pane_id" to "p-sleep", "workspace_id" to "w1", "tab_id" to "t-sleep", "agent" to "claude", "agent_status" to "idle", "sleeping" to true),
                        JsonValue.of("pane_id" to "p-shell", "workspace_id" to "w1", "tab_id" to "t-shell", "agent_status" to "idle"),
                        JsonValue.of("pane_id" to "p-idle", "workspace_id" to "w1", "tab_id" to "t-idle", "agent" to "codex", "agent_status" to "idle"),
                    ),
                ),
            ),
        )
        val activeLeads = setOf("p-lead", "p-sleep", "p-shell")
        val (working, settled) = AgentAttention.split(snap, snap.workspaces, AgentSort.Herdr, emptyList(), null, activeLeadPanes = activeLeads)
        assertEquals(listOf("t-lead"), working.map { it.id })
        assertEquals(listOf("t-sleep", "t-shell", "t-idle"), settled.map { it.id })
    }
}
