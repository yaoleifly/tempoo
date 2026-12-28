package me.yetone.alma.agents

import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** X: C2hhh1992761 — a lead that started many agents filled the list with
 *  them after they finished. Finished ones fold under one row; the open
 *  chat, one at work or asking, and agents a person opened stay rows. */
class AgentKidFoldTest {
    private data class K(val tab: String, val status: String, val parent: String? = null)

    private fun snapshot(kids: List<K>): HerdrSnapshot {
        val all = listOf(K("lead", "idle")) + kids
        val tabs = all.map { JsonValue.of("tab_id" to it.tab, "workspace_id" to "w1") }
        val panes = all.map {
            val p = mutableListOf<Pair<String, Any?>>("pane_id" to it.tab + "p", "workspace_id" to "w1", "tab_id" to it.tab, "agent" to "claude", "agent_status" to it.status)
            if (it.parent != null) p += "parent_pane_id" to it.parent
            JsonValue.of(*p.toTypedArray())
        }
        return HerdrSnapshot.from(
            JsonValue.of(
                "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w1", "label" to "alma"))),
                "tabs" to JsonValue.Arr(tabs), "panes" to JsonValue.Arr(panes),
            ),
        )
    }

    @Test fun foldsFinishedChildren() {
        val snap = snapshot(
            listOf(
                K("w1", "done"),
                K("w2", "working"),
                K("w3", "idle"),
                K("w4", "blocked"),
                K("h1", "done", parent = "leadp"), // hc run --bg helper
                K("s1", "idle"), // a tab a person opened
                K("w5", "done"), // the open chat
            ),
        )
        val under = mapOf("w1" to "lead", "w2" to "lead", "w3" to "lead", "w4" to "lead", "w5" to "lead")
        val kids = listOf("w1", "w2", "w3", "w4", "h1", "s1", "w5").map { snap.tab(it)!! }
        val openTab = AgentKidFold.openTab(AgentRoute.pane("w5p"), snap)
        assertEquals("w5", openTab)
        val done = { t: HerdrTab -> AgentKidFold.done(t, snap, under, openTab) }

        val (shown, folded) = AgentKidFold.shown(kids, done, open = false)
        assertEquals(3, folded)
        assertEquals(listOf("w2", "w4", "s1", "w5"), shown.map { it.id })

        val (all, folded2) = AgentKidFold.shown(kids, done, open = true)
        assertEquals(3, folded2)
        assertEquals(kids.size, all.size)

        // One finished child stays a row: a fold row would save nothing.
        val (one, none) = AgentKidFold.shown(kids.take(2), done, open = false)
        assertEquals(0, none)
        assertEquals(2, one.size)
    }

    @Test fun aChildAtWorkAgainUnfolds() {
        val under = mapOf("w1" to "lead", "w2" to "lead")
        val idle = snapshot(listOf(K("w1", "done"), K("w2", "idle")))
        assertTrue(AgentKidFold.done(idle.tab("w1")!!, idle, under, null))
        val back = snapshot(listOf(K("w1", "working"), K("w2", "idle")))
        assertFalse(AgentKidFold.done(back.tab("w1")!!, back, under, null))
        val (shown, folded) = AgentKidFold.shown(listOf("w1", "w2").map { back.tab(it)!! }, { AgentKidFold.done(it, back, under, null) }, open = false)
        assertEquals(0, folded)
        assertEquals(2, shown.size)
    }

    @Test fun parsesParentPane() {
        val snap = snapshot(listOf(K("h1", "done", parent = "leadp")))
        assertEquals("leadp", snap.pane("h1p")!!.parentPaneID)
        assertEquals(null, snap.pane("leadp")!!.parentPaneID)
    }

    @Test fun label() {
        assertEquals("3 finished", AgentKidFold.label(3, lang = "en"))
        assertEquals("3 个已完成", AgentKidFold.label(3, lang = "zh"))
        assertEquals("완료 3개", AgentKidFold.label(3, lang = "ko"))
    }

    @Test fun kidTreeRoleAssignment() {
        assertEquals(KidTreeRole.Last, KidTreeRole.child(index = 0, count = 1, hasFoldRow = false))
        assertEquals(KidTreeRole.Middle, KidTreeRole.child(index = 0, count = 1, hasFoldRow = true))
        assertEquals(KidTreeRole.Middle, KidTreeRole.child(index = 0, count = 2, hasFoldRow = false))
        assertEquals(KidTreeRole.Last, KidTreeRole.child(index = 1, count = 2, hasFoldRow = false))
        assertEquals(KidTreeRole.Middle, KidTreeRole.child(index = 1, count = 2, hasFoldRow = true))
    }

    @Test fun fiveAgentTreeMixedTabsAndLeadPanePriority() {
        fun pane(id: String, tab: String, ws: String = "w1", agent: String? = "omp", status: String = "idle", parent: String? = null): JsonValue {
            val fields = mutableListOf<Pair<String, Any?>>(
                "pane_id" to id, "workspace_id" to ws, "tab_id" to tab, "agent_status" to status,
            )
            if (agent != null) fields += "agent" to agent
            if (parent != null) fields += "parent_pane_id" to parent
            return JsonValue.of(*fields.toTypedArray())
        }
        val snap = HerdrSnapshot.from(
            JsonValue.of(
                "workspaces" to JsonValue.Arr(listOf(
                    JsonValue.of("workspace_id" to "w1", "label" to "proj"),
                    JsonValue.of("workspace_id" to "w2", "label" to "other"),
                )),
                "tabs" to JsonValue.Arr(listOf(
                    JsonValue.of("tab_id" to "t-c3", "workspace_id" to "w1"),
                    JsonValue.of("tab_id" to "t-c4", "workspace_id" to "w2"),
                    JsonValue.of("tab_id" to "t-main", "workspace_id" to "w1"),
                )),
                "panes" to JsonValue.Arr(listOf(
                    pane("p-c1", "t-main", status = "working", parent = "p-main"),
                    pane("p-main", "t-main", status = "idle"),
                    pane("p-c2", "t-main", status = "done", parent = "p-main"),
                    pane("p-c3", "t-c3", status = "working", parent = "p-main"),
                    pane("p-c4", "t-c4", ws = "w2", status = "done", parent = "p-main"),
                )),
            ),
        )
        val mainTab = snap.tab("t-main")!!
        assertEquals("p-main", snap.leadPane(mainTab)?.id)

        val under = AgentSwarmTeam.under(snap, emptyList())
        assertEquals(mapOf("t-c3" to "t-main", "t-c4" to "t-main"), under)

        val sameTabKids = AgentAttention.furtherPanes(mainTab, snap)
        assertEquals(listOf("p-c1", "p-c2"), sameTabKids.map { it.id })
        val workerTabs = AgentAttention.workers(mainTab, snap, under)
        assertEquals(listOf("t-c3", "t-c4"), workerTabs.map { it.id })

        val (working, settled) = AgentAttention.split(snap, snap.workspaces, AgentSort.Herdr, emptyList(), null, emptySet(), under)
        assertEquals(listOf("t-main"), working.map { it.id })
        assertTrue(settled.isEmpty())

        // Finished same-tab helper + finished separate-tab child fold together (2 finished -> folded=2).
        val combined: List<Any> = sameTabKids + workerTabs
        val (shown, folded) = AgentKidFold.shown(
            combined,
            { item ->
                when (item) {
                    is HerdrPane -> AgentKidFold.donePane(item, under, null)
                    is HerdrTab -> AgentKidFold.done(item, snap, under, null)
                    else -> false
                }
            },
            open = false,
        )
        assertEquals(2, folded)
        assertEquals(2, shown.size)
    }

    @Test fun parentFoldHidesWorkingAndDoneKeepsBlockedAndOpen() {
        val snap = snapshot(
            listOf(
                K("w1", "working"),
                K("w2", "working"),
                K("w3", "done"),
                K("w4", "blocked"),
                K("w5", "done"),
                K("s1", "idle"),
            ),
        )
        val under = listOf("w1", "w2", "w3", "w4", "w5").associateWith { "lead" }
        val kids = listOf("w1", "w2", "w3", "w4", "w5", "s1").map { snap.tab(it)!! }
        val openTab = AgentKidFold.openTab(AgentRoute.pane("w5p"), snap)

        // Expanded parent keeps existing finished-fold behavior.
        val expanded = AgentKidFold.shownWithParentFold(
            kids,
            done = { AgentKidFold.done(it, snap, under, openTab) },
            pinned = { AgentKidFold.pinnedWhenParentFolded(it, snap, openTab) },
            open = false,
            parentFolded = false,
        )
        assertEquals(0, expanded.hidden)
        assertEquals(0, expanded.folded)
        assertEquals(kids.size, expanded.shown.size)

        // Collapsed parent hides working, done, and split children, keeping only blocked and open.
        val collapsed = AgentKidFold.shownWithParentFold(
            kids,
            done = { AgentKidFold.done(it, snap, under, openTab) },
            pinned = { AgentKidFold.pinnedWhenParentFolded(it, snap, openTab) },
            open = false,
            parentFolded = true,
        )
        assertEquals(0, collapsed.folded)
        assertEquals(4, collapsed.hidden)
        assertEquals(listOf("w4", "w5"), collapsed.shown.map { it.id })

        // Single working child collapses completely.
        val single = AgentKidFold.shownWithParentFold(
            listOf(snap.tab("w1")!!),
            done = { AgentKidFold.done(it, snap, under, null) },
            pinned = { AgentKidFold.pinnedWhenParentFolded(it, snap, null) },
            open = false,
            parentFolded = true,
        )
        assertTrue(single.shown.isEmpty())
        assertEquals(0, single.folded)
        assertEquals(1, single.hidden)

        // Storage round-trip.
        val encoded = AgentKidFold.encodeFoldedParents(setOf("t2", "t1", ""))
        assertEquals("t1\nt2", encoded)
        assertEquals(setOf("t1", "t2"), AgentKidFold.decodeFoldedParents(encoded))
        assertEquals(null, AgentKidFold.encodeFoldedParents(emptySet()))
    }
}
