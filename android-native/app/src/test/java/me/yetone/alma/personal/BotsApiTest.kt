package me.yetone.alma.personal

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.assertFalse
import java.time.Instant
import java.time.LocalDate
import java.util.Locale
import org.junit.Test

/** Wire-contract decoding and live speaking-bot state tests (port of BotsTests.swift). */
class BotsApiTest {
    private fun json(s: String): JsonValue = requireNotNull(JsonValue.parse(s))

    /** A bot's bound chats ride on its profile; a chat without an id is dropped (X: Ari_Yin_). */
    @Test fun decodesBotChannelBindings() {
        val bot = BotProfile.from(
            json(
                """
                {"id": "writer", "slug": "writer", "name": "Writer",
                 "channels": [
                   {"platform": "feishu", "chatId": "oc_1", "name": "Design review", "botId": "writer"},
                   {"platform": "weixin", "chatId": "wx_yin", "botId": "writer"},
                   {"platform": "telegram", "chatId": ""}
                 ]}
                """.trimIndent(),
            ),
        )
        assertEquals(listOf("feishu:oc_1", "weixin:wx_yin"), bot?.channels?.map { it.id })
        assertEquals("Design review", bot?.channels?.first()?.displayName)
        assertEquals("wx_yin", bot?.channels?.last()?.displayName)
        assertEquals(emptyList<BotChannelBinding>(), BotProfile.from(json("""{"id": "alma"}"""))?.channels)
    }

    /** The bind sheet offers external chats only, minus the bot's own. */
    @Test fun bindableChatsSkipTeamChannelsAndOwnChats() {
        val targets = listOf(
            GroupTarget("team_channel", "team", "t1", "General"),
            GroupTarget("external_group", "feishu", "oc_1", "Design review"),
            GroupTarget("external_dm", "weixin", "wx_yin", "Yin"),
        )
        assertEquals(listOf("wx_yin"), bindableChats(targets, setOf("feishu:oc_1")).map { it.targetId })
    }

    @Test fun decodesBotProposalNestedInputAndTemplateDescription() {
        val proposal = BotProposal.from(
            json(
                """
                {
                  "id": "bprop_abc",
                  "proposedByBotId": "alma",
                  "reason": "Dedicated security reviews",
                  "status": "pending",
                  "input": {
                    "name": "SecBot",
                    "slug": "sec",
                    "avatar": "🛡️",
                    "color": "#ef4444",
                    "description": "Audits code changes"
                  }
                }
                """.trimIndent(),
            ),
        )
        assertNotNull(proposal)
        assertEquals("SecBot", proposal!!.name)
        assertEquals("sec", proposal.slug)
        assertEquals("Audits code changes", proposal.description)
        assertEquals("Dedicated security reviews", proposal.reason)
        assertEquals("🛡️", proposal.avatar)

        val tpl = BotTemplate.from(
            json(
                """
                {
                  "id": "designer",
                  "name": "Designer",
                  "slug": "designer",
                  "avatar": "🎨",
                  "color": "#ec4899",
                  "description": "Visual craft and UX critiques"
                }
                """.trimIndent(),
            ),
        )
        assertNotNull(tpl)
        assertEquals("Visual craft and UX critiques", tpl!!.summary)
        assertEquals("designer", tpl.slug)
    }

    @Test fun decodesRoomGoalAndRuntimeTurnCounter() {
        val room = BotRoom.from(
            json(
                """
                {
                  "threadId": "th_room_42",
                  "title": "Launch Squad",
                  "mode": "roundtable",
                  "maxConsecutiveTurns": 6,
                  "budgetUsd": 5.0,
                  "spentUsd": 1.25,
                  "paused": false,
                  "members": [
                    {"botId": "alma", "slug": "alma", "name": "Alma", "color": "#6366f1", "role": "lead"},
                    {"botId": "bot_dev", "slug": "dev", "name": "Dev", "avatar": "🛠️", "color": "#10b981", "role": "member"}
                  ],
                  "goal": {
                    "id": "goal_1",
                    "roomThreadId": "th_room_42",
                    "title": "Ship v2",
                    "objective": "Ship across Desktop, iOS, and Android",
                    "acceptanceCriteria": ["All tests green"],
                    "decisions": [{"text": "Use native UI", "byBotId": "alma", "at": "2026-12-17T00:00:00Z"}],
                    "status": "executing",
                    "tasks": [
                      {"id": "gtask_1", "goalId": "goal_1", "title": "Implement API", "ownerBotId": "bot_dev", "dependsOn": [], "status": "done", "resultSummary": "Merged"}
                    ]
                  },
                  "runtime": {
                    "speakingBotId": "bot_dev",
                    "queuedBotIds": ["alma"],
                    "consecutiveBotTurns": 4
                  }
                }
                """.trimIndent(),
            ),
        )
        assertNotNull(room)
        assertEquals("roundtable", room!!.mode)
        assertEquals(4, room.consecutiveBotTurns)
        assertEquals(2, room.members.size)
        assertEquals("Ship v2", room.activeGoal?.title)
        assertEquals("Merged", room.activeGoal?.tasks?.first()?.resultSummary)
        assertEquals("Use native UI", room.activeGoal?.decisions?.first()?.text)
        // A Mac from before concurrent rooms says nothing of who is thinking.
        assertNull(room.thinkingBotIds)
    }

    @Test fun thinkingBotsAreEveryMemberThinkingNow() {
        val room = BotRoom.from(
            json(
                """
                {
                  "threadId": "th_room_7",
                  "title": "All",
                  "members": [
                    {"botId": "alma", "slug": "alma", "name": "Alma"},
                    {"botId": "bot_dev", "slug": "dev", "name": "Dev"},
                    {"botId": "bot_pm", "slug": "pm", "name": "PM"}
                  ],
                  "runtime": {"thinkingBotIds": ["bot_dev", "alma", "bot_gone"]}
                }
                """.trimIndent(),
            ),
        )!!
        // Read from the room; a bot that left is not named.
        assertEquals(listOf("bot_dev", "alma"), room.thinkingBotIds?.take(2))
        val model = BotsModel(CoroutineScope(SupervisorJob() + Dispatchers.Unconfined))
        model.devSeed(listOf(room))
        assertEquals(listOf("Dev", "Alma"), model.thinkingBots("th_room_7").map { it.name })

        // The newest room_state_changed says who, before any refetch.
        model.handleRoomChanged(json("""{"threadId":"th_room_7","thinkingBotIds":["bot_pm","bot_dev","alma"]}"""))
        assertEquals(listOf("PM", "Dev", "Alma"), model.thinkingBots("th_room_7").map { it.name })
        // An event without the list (an older Mac) leaves it as it was.
        model.handleRoomChanged(json("""{"threadId":"th_room_7"}"""))
        assertEquals(3, model.thinkingBots("th_room_7").size)

        // The room stops generating: no one is thinking.
        model.handleThreadGenerating("th_room_7", false, json("""{"id":"th_room_7","isGenerating":false,"reason":"reset"}"""))
        assertEquals(emptyList<String>(), model.thinkingBots("th_room_7").map { it.name })
    }

    @Test fun tracksAndClearsSpeakingBotFromThreadGeneratingEvents() {
        val model = BotsModel(CoroutineScope(SupervisorJob() + Dispatchers.Unconfined))
        model.handleThreadGenerating(
            threadId = "th_room_1",
            isGenerating = true,
            data = json("""{"id":"th_room_1","isGenerating":true,"botAuthor":{"botId":"bot_dev","slug":"dev","name":"Dev","avatar":"🛠️","color":"#10b981"}}"""),
        )
        assertEquals("dev", model.speakingBot("th_room_1")?.slug)
        assertEquals("Dev", model.speakingBot("th_room_1")?.name)

        model.handleThreadGenerating(
            threadId = "th_room_1",
            isGenerating = false,
            data = json("""{"id":"th_room_1","isGenerating":false}"""),
        )
        assertNull(model.speakingBot("th_room_1"))
    }

    @Test
    fun groupRoomTitleNamesTheRoomAfterItsBots() {
        assertEquals("", botGroupRoomTitle(emptyList(), lang = "en"))
        assertEquals("Ada", botGroupRoomTitle(listOf("Ada"), lang = "en"))
        assertEquals("Ada & Bo", botGroupRoomTitle(listOf("Ada", "Bo"), lang = "en"))
        assertEquals("Ada, Bo & Cy", botGroupRoomTitle(listOf("Ada", "Bo", "Cy"), lang = "en"))
        assertEquals("Ada, Bo & 3 more", botGroupRoomTitle(listOf("Ada", "Bo", "Cy", "Di", "Ed"), lang = "en"))
        assertEquals("Ada 和 Bo", botGroupRoomTitle(listOf("Ada", "Bo"), lang = "zh"))
        assertEquals("Ada、Bo 和另外 3 位", botGroupRoomTitle(listOf("Ada", "Bo", "Cy", "Di", "Ed"), lang = "zh"))
        assertEquals("Ada, Bo", botGroupRoomTitle(listOf("Ada", "Bo"), lang = "ko"))
        assertEquals("Ada, Bo 외 3명", botGroupRoomTitle(listOf("Ada", "Bo", "Cy", "Di", "Ed"), lang = "ko"))
    }

    // MARK: - A bot's routines and memory

    @Test fun decodesBotMemory() {
        val m = BotMemory.from(
            json(
                """
                {"dir": "/u/.config/alma/bots/writer", "memoryPath": "/u/.config/alma/bots/writer/MEMORY.md",
                 "memory": "# Memory\n- Ships on Fridays",
                 "notes": [{"date": "2026-12-20", "path": "memory/2026-12-20.md", "size": 1830},
                           {"date": "", "path": "x"}, {"date": "2026-12-19", "path": "memory/2026-12-19.md"}],
                 "people": [{"name": "Ada", "path": "people/ada.md"}, {"path": "people/nobody.md"}]}
                """.trimIndent(),
            ),
        )
        assertNotNull(m)
        assertEquals("# Memory\n- Ships on Fridays", m!!.memory)
        assertEquals(listOf("2026-12-20", "2026-12-19"), m.notes.map { it.date })
        assertEquals(1830L, m.notes[0].size)
        assertEquals(0L, m.notes[1].size)
        assertEquals(listOf("Ada"), m.people.map { it.name })
        // An empty bot still has a memory; a body with none of it is not one.
        assertNotNull(BotMemory.from(json("""{"dir": "/d", "memory": "", "notes": [], "people": []}""")))
        assertNull(BotMemory.from(json("""{"error": "nope"}""")))
        assertNull(BotMemory.from(null))
    }

    @Test fun decodesMemorySearchHits() {
        val hits = json(
            """
            {"results": [
              {"source": "file", "path": "/b/writer/memory/2026-12-18.md", "line": 12, "text": "  Ada prefers short PRs  "},
              {"source": "file", "path": "/b/writer/MEMORY.md", "line": 3, "text": "Ships on Fridays"},
              {"source": "file", "path": "/b/writer/people/ada.md", "line": 0, "text": "Ada"},
              {"source": "memory", "id": "m1", "content": "Likes tea", "score": 0.82},
              {"source": "file", "path": "/b/x.md", "text": "   "}
            ]}
            """.trimIndent(),
        )["results"]!!.array!!.mapNotNull { BotMemoryHit.from(it) }
        assertEquals(4, hits.size)
        assertEquals("Ada prefers short PRs", hits[0].text)
        assertEquals("2026-12-18", hits[0].noteDate)
        assertEquals("memory/2026-12-18.md:12", hits[0].place)
        assertNull(hits[1].noteDate)
        assertEquals("MEMORY.md:3", hits[1].place)
        assertEquals("people/ada.md", hits[2].place)
        assertEquals("memory", hits[3].source)
        assertEquals("Likes tea", hits[3].text)
        assertEquals(0.82, hits[3].score!!, 1e-9)
        assertNull(hits[3].place)
    }

    @Test fun decodesBotRoutineDelivery() {
        val r = Routine.from(
            json(
                """
                {"id": "j1", "name": "Standup", "scheduleType": "cron", "schedule": "30 9 * * 1-5", "enabled": true,
                 "executionMode": "isolated",
                 "payload": {"botId": "writer", "agentTurn": "Post the standup", "timezone": "Asia/Shanghai",
                             "deliverTo": "oc_1", "deliveryPlatform": "feishu", "model": "", "reasoningEffort": "high"}}
                """.trimIndent(),
            ),
        )!!
        assertEquals("writer", r.botId)
        assertEquals("oc_1", r.deliverTo)
        assertEquals("feishu", r.deliveryPlatform)
        assertNull(r.model)
        assertEquals("high", r.reasoningEffort)
        val dm = Routine.from(json("""{"id": "j2", "scheduleType": "every", "schedule": "2h", "payload": {"botId": "writer", "agentTurn": "x", "deliverTo": null}}"""))!!
        assertNull(dm.deliverTo)
        assertNull(dm.deliveryPlatform)
    }

    @Test fun encodesDmRoutineForCreate() {
        val d = BotRoutineDraft(prompt = "  Summarize my inbox\nand calendar  ", hour = 7, minute = 30)
        assertNull(d.problem())
        val body = d.createBody("writer", timezone = "Asia/Shanghai")
        assertEquals("Summarize my inbox", body["name"]?.string)
        assertEquals("cron", body["scheduleType"]?.string)
        assertEquals("30 7 * * *", body["schedule"]?.string)
        assertEquals("main", body["executionMode"]?.string)
        val p = body["payload"]!!
        assertEquals("writer", p["botId"]?.string)
        assertEquals("Summarize my inbox\nand calendar", p["agentTurn"]?.string)
        assertEquals("Asia/Shanghai", p["timezone"]?.string)
        // A create leaves out what it doesn't set.
        assertNull(p["deliverTo"])
        assertNull(p["model"])
        assertNull(p["reasoningEffort"])
    }

    @Test fun encodesChannelRoutineAndClearsOnPatch() {
        val ch = BotRoutineDraft(
            name = "Standup", prompt = "Post the standup", mode = BotRoutineDraft.Mode.Every, everyN = 30, everyUnit = 'm',
            deliveryPlatform = "feishu", deliverTo = "oc_1", model = "openai:gpt-5", reasoningEffort = "low",
        )
        val c = ch.createBody("writer", timezone = "UTC")
        assertEquals("every", c["scheduleType"]?.string)
        assertEquals("30m", c["schedule"]?.string)
        assertEquals("isolated", c["executionMode"]?.string)
        assertEquals("oc_1", c["payload"]?.get("deliverTo")?.string)
        assertEquals("feishu", c["payload"]?.get("deliveryPlatform")?.string)
        assertEquals("openai:gpt-5", c["payload"]?.get("model")?.string)
        assertEquals("low", c["payload"]?.get("reasoningEffort")?.string)
        // Interval schedules carry no time zone.
        assertNull(c["payload"]?.get("timezone"))

        // Moved back to the 1:1 chat with the defaults: the merge must clear them.
        val back = ch.copy(deliverTo = null, deliveryPlatform = null, model = null, reasoningEffort = null)
        val p = back.patchBody("writer", timezone = "UTC")
        assertEquals("main", p["executionMode"]?.string)
        assertEquals(JsonValue.Null, p["payload"]?.get("deliverTo"))
        assertEquals(JsonValue.Null, p["payload"]?.get("deliveryPlatform"))
        assertEquals(JsonValue.Null, p["payload"]?.get("model"))
        assertEquals("", p["payload"]?.get("reasoningEffort")?.string)
        assertEquals("writer", p["payload"]?.get("botId")?.string)
    }

    @Test fun encodesOnceAndCron() {
        val now = Instant.parse("2026-12-20T08:00:00Z")
        val once = BotRoutineDraft(prompt = "Remind me", mode = BotRoutineDraft.Mode.Once, at = Instant.parse("2026-12-21T09:15:42Z"))
        assertNull(once.problem(now))
        assertEquals("at", once.scheduleType)
        assertEquals("2026-12-21T09:15:00Z", once.schedule)
        assertEquals("Pick a time in the future", once.copy(at = Instant.parse("2026-12-19T09:00:00Z")).problem(now))
        assertEquals("Pick a time in the future", once.copy(at = null).problem(now))

        val cron = BotRoutineDraft(prompt = "x", mode = BotRoutineDraft.Mode.Cron, cron = "  0   9 * *  1-5 ")
        assertEquals("0 9 * * 1-5", cron.schedule)
        assertNull(cron.problem(now))
        assertEquals("Not a cron expression", cron.copy(cron = "every day").problem(now))
        assertEquals("Say what to do", cron.copy(prompt = "  ").problem(now))
        assertEquals("Pick an interval", BotRoutineDraft(prompt = "x", mode = BotRoutineDraft.Mode.Every, everyN = 0).problem(now))
    }

    @Test fun derivesRoutineNameFromPrompt() {
        assertEquals("Mine", BotRoutineDraft(name = " Mine ", prompt = "x").effectiveName)
        val long = "Read every unread email and write a short digest of what needs me"
        val n = BotRoutineDraft(prompt = long).effectiveName
        assertTrue(n.length <= 40)
        assertTrue(n.endsWith("…"))
        assertEquals("", BotRoutineDraft().effectiveName)
    }

    @Test fun savedRoutineReadsBackIntoTheEditor() {
        fun routine(type: String, schedule: String) = Routine.from(
            json("""{"id": "j", "name": "N", "scheduleType": "$type", "schedule": "$schedule", "payload": {"agentTurn": "Do it", "deliverTo": "oc_1", "deliveryPlatform": "feishu", "reasoningEffort": "high"}}"""),
        )!!
        val daily = BotRoutineDraft.from(routine("cron", "5 18 * * *"))
        assertEquals(BotRoutineDraft.Mode.Daily, daily.mode)
        assertEquals(18, daily.hour)
        assertEquals(5, daily.minute)
        assertEquals("5 18 * * *", daily.schedule)
        assertEquals("Do it", daily.prompt)
        assertEquals("oc_1", daily.deliverTo)
        assertEquals("high", daily.reasoningEffort)
        assertTrue(daily.toChannel)

        val weekdays = BotRoutineDraft.from(routine("cron", "0 9 * * 1-5"))
        assertEquals(BotRoutineDraft.Mode.Cron, weekdays.mode)
        assertEquals("0 9 * * 1-5", weekdays.schedule)

        val every = BotRoutineDraft.from(routine("every", "2h"))
        assertEquals(BotRoutineDraft.Mode.Every, every.mode)
        assertEquals(2, every.everyN)
        assertEquals('h', every.everyUnit)
        assertEquals("2h", every.schedule)

        val once = BotRoutineDraft.from(routine("at", "2026-12-24T10:00:00Z"))
        assertEquals(BotRoutineDraft.Mode.Once, once.mode)
        assertEquals(Instant.parse("2026-12-24T10:00:00Z"), once.at)
        assertFalse(BotRoutineDraft().toChannel)
    }

    @Test fun summarizesBotRoutineSchedules() {
        val channels = listOf(BotChannelBinding("feishu", "oc_1", "Design review", "writer"))
        fun routine(type: String, schedule: String, deliverTo: String? = null) = Routine.from(
            json(
                """{"id": "j", "scheduleType": "$type", "schedule": "$schedule", "payload": {"agentTurn": "x"""" +
                    (deliverTo?.let { """, "deliverTo": "$it", "deliveryPlatform": "feishu"""" } ?: "") + "}}",
            ),
        )!!
        assertEquals("Daily 09:00", botRoutineSummary(routine("cron", "0 9 * * *"), channels))
        assertEquals("Weekdays 09:30 · Design review", botRoutineSummary(routine("cron", "30 9 * * 1-5", "oc_1"), channels))
        assertEquals("Every 2 hours", botRoutineSummary(routine("every", "2h"), channels))
        assertEquals("Every 30 min · oc_gone", botRoutineSummary(routine("every", "30m", "oc_gone"), channels))
        assertEquals("Daily 07:30", RoutineSchedule.describe(BotRoutineDraft(prompt = "x", hour = 7, minute = 30).preview()))
    }

    @Test fun memoryPreviewAndNoteLabels() {
        assertEquals("Ships on Fridays · Ada prefers short PRs", memoryPreview("# Memory\n\n- Ships on Fridays\n* Ada prefers short PRs\n- Third"))
        assertNull(memoryPreview("# Memory\n\n---\n"))
        val today = LocalDate.parse("2026-12-20")
        assertEquals("Fri, Dec 18", noteDateLabel("2026-12-18", today, lang = "en", locale = Locale.US))
        assertEquals("Dec 18, 2025", noteDateLabel("2025-12-18", today, lang = "en", locale = Locale.US))
        assertEquals("not-a-date", noteDateLabel("not-a-date", today, lang = "en", locale = Locale.US))
        assertEquals("12月18日 周五", noteDateLabel("2026-12-18", today, lang = "zh", locale = Locale.US, chineseLocale = Locale.SIMPLIFIED_CHINESE))
        assertEquals("12月18日 週五", noteDateLabel("2026-12-18", today, lang = "zh", locale = Locale.US, chineseLocale = Locale.TRADITIONAL_CHINESE))
        assertEquals("12월 18일 (금)", noteDateLabel("2026-12-18", today, lang = "ko", locale = Locale.US))
        assertEquals("1.8 KB", byteSize(1830))
        assertEquals("512 B", byteSize(512))
    }

    @Test fun decodesBotProactive() {
        assertTrue(BotProfile.from(json("""{"id": "writer", "name": "Writer", "proactive": true}"""))!!.proactive)
        assertFalse(BotProfile.from(json("""{"id": "writer", "name": "Writer"}"""))!!.proactive)
    }
}
