package me.yetone.alma.legion

import me.yetone.alma.networking.LeadComputer
import me.yetone.alma.networking.LeadOpen
import me.yetone.alma.networking.LegionJson
import me.yetone.alma.networking.LegionView
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.KeyValue
import me.yetone.alma.support.PairingScoped
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import java.util.Locale

class LegionTest {
    private val was = Locale.getDefault()
    @Before fun english() = Locale.setDefault(Locale.US)
    @After fun restore() = Locale.setDefault(was)

    // An OpView as GET /api/legion/op answers it (electron/legion/core.ts),
    // with fields the phone doesn't read (segments, churn, estimate) left in.
    private val fixture = """
    {
      "op": {
        "id": "op1", "squadId": "sq1", "task": "Move payments onto the ledger", "lead": "alma:t-cmd",
        "state": "active", "phase": "battle", "round": 2, "cost": 1.2399,
        "estimate": {"minutes": 40, "cost": 3.5, "spread": 0.3},
        "rounds": [
          {"title": "Groundwork", "tasks": [{"callsign": "iron-wolf", "what": "Schema", "area": "server/ledger", "est": 12}]},
          {"title": "Payments", "maxRework": 1, "tasks": [{"callsign": "grey-heron", "what": "Move payments"}, {"what": "no callsign"}]}
        ],
        "members": [
          {"callsign": "iron-wolf", "unitId": "u1", "role": "eng", "agent": "claude", "model": "opus", "state": "done", "segments": [{"t": 1}], "cost": 0.5, "ref": "alma:t-1"},
          {"callsign": "grey-heron", "unitId": "u2", "role": "eng", "agent": "codex", "state": "working", "segments": [], "cost": 0.47, "ref": "herdr:mac-2/p5"},
          {"callsign": "quiet-fox", "unitId": "u3", "role": "rev", "agent": "pi", "state": "needs_you", "segments": [], "cost": 0.25},
          {"callsign": "red-owl", "unitId": "u4", "role": "sco", "agent": "agy", "state": "starting", "segments": [], "cost": 0},
          {"unitId": "u5", "role": "eng", "agent": "claude", "state": "working"}
        ],
        "asks": [
          {"id": "a1", "from": "grey-heron", "text": "Refunds too?", "options": ["Yes", "Next round"], "at": 1765190000000},
          {"id": "a0", "from": "grey-heron", "text": "Old one", "options": [], "at": 1765180000000, "answer": "ok", "answeredAt": 1765181000000},
          {"id": "a2", "from": "quiet-fox", "text": "Rework?", "options": ["once_more", "withdraw"], "kind": "rework", "at": 1765190001000},
          {"id": "a3", "from": "commander", "text": "Over budget", "options": ["raise", "end"], "kind": "budget", "at": 1765190002000},
          {"id": "a4", "from": "commander", "text": "Which database?", "options": [], "at": 1765190003000},
          {"id": "a5", "from": "quiet-fox", "text": "Run go test?", "options": [], "auto": true, "at": 1765190004000},
          {"id": "a6", "from": "red-owl", "text": "Closed by itself", "options": [], "auto": true, "at": 1765190004000, "answeredAt": 1765190005000}
        ],
        "board": {"regions": [
          {"dir": "server/ledger", "kind": "dir", "churn": 4, "cells": [{"q": 0, "r": 0}, {"q": 1, "r": -1}, {"q": "x"}], "scouted": true, "owner": "iron-wolf", "state": "taken", "progress": 1},
          {"dir": "docs", "kind": "dir", "churn": 1, "cells": [{"q": -1, "r": 0}], "scouted": false, "state": "idle", "progress": 3}
        ]}
      },
      "squad": {"id": "sq1", "name": "Payments", "formation": "relay", "cwd": "/x", "orders": {"budget": 5, "maxRounds": 4}, "objectives": []},
      "progress": {"iron-wolf": 1, "grey-heron": 0.4, "bad": "x"}
    }
    """.trimIndent()

    private fun view(json: String = fixture): LegionView = LegionJson.view(JsonValue.parse(json))!!

    private fun withOp(patch: String): LegionView =
        view("""{"op": {"id": "o", "state": "active"${if (patch.isEmpty()) "" else ", $patch"}}, "squad": {"name": "S", "orders": {"budget": 2.5}}}""")

    @Test fun decodesAnOpView() {
        val v = view()
        val op = v.op
        assertEquals("op1", op.id)
        assertEquals("alma:t-cmd", op.lead)
        assertTrue(op.active)
        assertFalse(op.briefing)
        assertFalse(op.paused)
        assertEquals(2, op.round)
        assertEquals(1.2399, op.cost, 1e-9)
        assertEquals(listOf("Groundwork", "Payments"), op.rounds.map { it.title })
        assertEquals(12.0, op.rounds[0].tasks[0].est!!, 0.0)
        assertEquals(1, op.rounds[1].tasks.size) // a task with no callsign is dropped
        // A member with no callsign is dropped; the rest keep their order.
        assertEquals(listOf("iron-wolf", "grey-heron", "quiet-fox", "red-owl"), op.members.map { it.callsign })
        assertEquals("opus", op.members[0].model)
        assertNull(op.members[1].model)
        assertEquals("rev", op.members[2].role)
        assertEquals(0.47, op.members[1].cost, 1e-9)
        assertEquals(7, op.asks.size)
        assertEquals(listOf("a1", "a2", "a3", "a4", "a5"), op.openAsks.map { it.id })
        assertEquals("rework", op.asks[2].kind)
        assertEquals(2, op.regions.size)
        assertEquals(2, op.regions[0].cells.size) // a cell with no r is dropped
        assertEquals("iron-wolf", op.regions[0].owner)
        assertFalse(op.regions[1].scouted)
        assertEquals(1.0, op.regions[1].progress, 0.0) // clamped
        assertEquals("Payments", v.squad.name)
        assertEquals(5.0, v.squad.budget, 0.0)
        assertEquals(0.4, v.progressOf("grey-heron"), 0.0)
        assertEquals(0.0, v.progressOf("quiet-fox"), 0.0)
        assertFalse("bad" in v.progress)
    }

    @Test fun notAnOpView() {
        assertNull(LegionJson.view(JsonValue.parse("""{"error": "no operation"}""")))
        assertNull(LegionJson.view(JsonValue.parse("""{"op": {"state": "active"}}""")))
        assertNull(LegionJson.view(null))
        // An operation from before the battle: no phase, board, or rounds.
        val old = view("""{"op": {"id": "o", "lead": "alma:t", "state": "won"}, "squad": {"name": "S"}}""")
        assertFalse(old.op.active)
        assertNull(old.op.phase)
        assertTrue(old.op.regions.isEmpty())
        assertEquals(0.0, old.squad.budget, 0.0)
    }

    @Test fun summaryCounts() {
        val s = Legion.summary(view())
        assertEquals("Payments", s.name)
        assertEquals(LegionSummary.Stage.Round, s.stage)
        assertEquals(2, s.round)
        // needs_you (quiet-fox), an open ask (grey-heron, quiet-fox again), the commander's.
        assertEquals(3, s.needsYou)
        // red-owl starting; grey-heron works but waits on an answer.
        assertEquals(1, s.working)
        assertEquals("Round 2", Legion.stage(s))
        assertEquals("$1.24 / $5", Legion.spend(s))
    }

    @Test fun summaryStages() {
        val briefing = Legion.summary(withOp(""""phase": "briefing", "round": 0"""))
        assertEquals(LegionSummary.Stage.Briefing, briefing.stage)
        assertEquals("Briefing", Legion.stage(briefing))
        // The plan is filed: it waits for the user.
        val filed = Legion.summary(withOp(""""phase": "briefing", "round": 0, "rounds": [{"title": "One", "tasks": [{"callsign": "a", "what": "b"}]}]"""))
        assertEquals("To confirm", Legion.stage(filed))
        // Paused wins over the phase.
        val paused = Legion.summary(withOp(""""phase": "briefing", "paused": true"""))
        assertEquals("Paused", Legion.stage(paused))
        // Before the first round is numbered, it reads Round 1.
        val first = Legion.summary(withOp(""""phase": "battle""""))
        assertEquals("Round 1", Legion.stage(first))
        assertEquals(0, first.needsYou)
        assertEquals(0, first.working)
        assertEquals("$0.00 / $2.50", Legion.spend(first))
        // No budget: the spend alone.
        val free = Legion.summary(view("""{"op": {"id": "o", "cost": 0.5}, "squad": {"name": "  "}}"""))
        assertEquals("$0.50", Legion.spend(free))
        assertEquals("Legion", free.name)
    }

    @Test fun shownOnlyWhileActive() {
        assertTrue(withOp("").op.active)
        assertFalse(view("""{"op": {"id": "o", "state": "lost"}}""").op.active)
    }

    @Test fun titleCase() {
        assertEquals("Iron-Wolf", Legion.titleCase("iron-wolf"))
        assertEquals("Commander", Legion.titleCase("commander"))
        assertEquals("A-B-C", Legion.titleCase("a-b-c"))
        assertEquals("", Legion.titleCase(""))
    }

    @Test fun whoAsksAndHowItIsAnswered() {
        val v = view()
        // On top of the sheet, with who asks; one that closed itself is over.
        assertEquals(listOf("Grey-Heron", "Quiet-Fox", "Commander", "Commander", "Quiet-Fox"), v.op.openAsks.map { Legion.asker(v, it) })
        // Any words answer it, but not the budget, a rework or an approval.
        assertEquals(listOf("a1", "a4"), v.op.openAsks.filter { Legion.inWords(it) }.map { it.id })
        val rework = v.op.asks.first { it.id == "a2" }
        assertEquals(listOf("Once more", "Withdraw"), rework.options.map { Legion.option(rework, it) })
        val budget = v.op.asks.first { it.id == "a3" }
        assertEquals(listOf("Raise budget", "End"), budget.options.map { Legion.option(budget, it) })
        val plain = v.op.asks.first { it.id == "a1" }
        assertEquals("Yes", Legion.option(plain, "Yes"))
    }

    @Test fun refsOpen() {
        assertEquals(LeadOpen(threadId = "t-1"), Legion.openOf("alma:t-1"))
        assertEquals(LeadOpen(pane = "p5"), Legion.openOf("herdr:p5"))
        assertEquals(LeadOpen(pane = "p5", computer = LeadComputer("mac-2", "mac-2")), Legion.openOf("herdr:mac-2/p5"))
        assertNull(Legion.openOf(null))
        assertNull(Legion.openOf("alma:"))
        assertNull(Legion.openOf("other:x"))
    }

    @Test fun money() {
        assertEquals("$1.24", Legion.money(1.2399))
        assertEquals("$5", Legion.money(5.0, whole = true))
        assertEquals("$5.50", Legion.money(5.5, whole = true))
        assertEquals("$0.00", Legion.money(0.0))
    }

    @Test fun devFixtureDecodes() {
        val v = LegionJson.view(JsonValue.parse(DevLegion.json))
        assertNotNull(v)
        assertEquals(5, v!!.op.regions.size)
    }

    // A task typed for a squad and not sent is kept, each squad its own, and
    // an empty box keeps nothing (as LegionTests.testDraftPerSquad on iOS).
    @Test fun draftPerSquad() {
        val map = HashMap<String, String>()
        val saved = PairingScoped.store
        PairingScoped.store = object : KeyValue {
            override fun get(key: String) = map[key]
            override fun set(key: String, value: String?) { if (value == null) map.remove(key) else map[key] = value }
            override fun contains(key: String) = map.containsKey(key)
        }
        try {
            assertEquals("", LegionDraft.text("a"))
            LegionDraft.keep("Ship offline\nmode ", "a")
            assertEquals("Ship offline\nmode ", LegionDraft.text("a"))
            assertEquals("", LegionDraft.text("b"))
            LegionDraft.keep(" \n", "a")
            assertTrue(map.isEmpty())
        } finally {
            PairingScoped.store = saved
        }
    }

    @Test fun openRequestGoesStale() {
        val r = LegionOpenRequest("op1", "a1", at = 1_000L)
        assertTrue(r.fresh(now = 30_000L))
        assertFalse(r.fresh(now = 120_000L))
    }
}
