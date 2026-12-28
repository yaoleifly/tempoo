package me.yetone.alma.chat

import java.time.Instant
import java.time.ZoneId
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * A bot room and a bot's DM read like a messenger: which messages draw a
 * bubble, how one sender's run groups, and where the clock shows.
 */
class BotIMChatTest {
    private val zone: ZoneId = ZoneId.of("Asia/Shanghai")

    private fun at(hour: Int, minute: Int, second: Int = 0, day: Int = 21): Instant =
        Instant.parse("2026-12-%02dT%02d:%02d:%02dZ".format(day, hour, minute, second))

    private fun text(i: Int, t: String) = Part(index = i, kind = PartKind.Text, text = t)
    private fun reasoning(i: Int) = Part(index = i, kind = PartKind.Reasoning, text = "hm", state = "done")
    private fun tool(i: Int, name: String = "Bash") =
        Part(index = i, kind = PartKind.Tool, toolName = name, toolCallId = "c$i", state = "done")
    private fun image(i: Int, url: String = "http://localhost/img.png") =
        Part(index = i, kind = PartKind.File, mediaType = "image/png", url = url, filename = "img.png")

    private fun bot(botId: String, name: String) =
        JsonValue.of("botId" to botId, "slug" to botId, "name" to name)

    private fun message(
        id: String,
        role: MessageRole,
        parts: List<Part>,
        at: Instant,
        author: JsonValue? = null,
    ): ChatMessage {
        val meta = if (author == null) MessageMetadata() else MessageMetadata(JsonValue.of("botAuthor" to author))
        return ChatMessage(id, "t1", role, parts, meta, at)
    }

    @Test fun aReplyOfToolCallsAloneDrawsNoRow() {
        val rows = BotIMChat.rows(
            listOf(
                message("a", MessageRole.Assistant, listOf(reasoning(0), tool(1), Part(2, PartKind.StepStart)), at(7, 0), bot("luna", "Luna")),
            ),
            zone,
        )
        assertEquals(1, rows.size)
        assertNull(rows[0])
    }

    /** The main conversation is Alma's DM, drawn as this transcript, which
     *  never draws tool output — where `alma herdr new|send|card` print the
     *  chat's line. Each reply carries its chats as cards: words and cards,
     *  or the cards alone; the user's own message never makes one
     *  (yetone, 12-22: hc:t1fx and hc:t1fy showed no card). */
    @Test fun herdrChatsReachTheDMAsCards() {
        fun bash(i: Int, stdout: String) = Part(
            index = i, kind = PartKind.Tool, toolName = "Bash", toolCallId = "c$i", state = "output-available",
            output = JsonValue.of("stdout" to stdout, "stderr" to "", "exitCode" to 0),
        )
        val rows = BotIMChat.rows(
            listOf(
                message("u1", MessageRole.User, listOf(text(0, "这个是不是不应该显示？ ✅ Herdr chat started: hc:u0 [claude] in \"alma\"")), at(20, 34)),
                message("b1", MessageRole.Assistant, listOf(
                    bash(0, "The agent is working on it there.\n✅ Herdr chat started: hc:t1fx [claude] in \"alma\"\n"),
                    text(1, "我已开 chat 去修了。"),
                ), at(20, 34, 10)),
                message("b2", MessageRole.Assistant, listOf(
                    bash(0, "✅ Herdr chat continued: hc:t8n [claude] in \"alma\"\n"),
                    bash(1, "✅ Herdr chat: hc:t1fx [claude] in \"alma\" — 重启注入\n✅ Herdr chat: hc:t1fy [claude] in \"alma\" — 白屏\n"),
                    text(2, "补了卡片。"),
                ), at(20, 37)),
                message("b3", MessageRole.Assistant, listOf(bash(0, "✅ Herdr chat started: hc:t9a [codex] in \"alma\"\n")), at(20, 40)),
                message("b4", MessageRole.Assistant, listOf(bash(0, "ok\n")), at(20, 41)),
            ),
            zone,
        )
        assertEquals(listOf("u1", "b1", "b2", "b3", null), rows.map { it?.message?.id })
        assertEquals(emptyList<String>(), rows[0]!!.chats.map { it.paneID })
        assertEquals(listOf("hc:t1fx"), rows[1]!!.chats.map { it.paneID })
        assertEquals(false, rows[1]!!.chats[0].reused)
        assertEquals(listOf("hc:t8n", "hc:t1fx", "hc:t1fy"), rows[2]!!.chats.map { it.paneID })
        assertEquals(listOf(false, true, true), rows[2]!!.chats.map { it.shown })
        assertEquals(listOf("hc:t9a"), rows[3]!!.chats.map { it.paneID })
        assertEquals("", rows[3]!!.text)
    }

    @Test fun reasonsAndToolsNeverReachTheBubble() {
        val m = message(
            "a", MessageRole.Assistant,
            listOf(reasoning(0), text(1, "on it"), tool(2), text(3, "done")),
            at(7, 0), bot("luna", "Luna"),
        )
        assertEquals("on it\n\ndone", BotIMChat.visibleText(m))
    }

    /** A room's reply says what it was written with, as the computer recorded
     *  it (X: @ycyc0421); a bot whose model changed starts a new run, which
     *  names the new one. A 1:1 chat draws no name, so nothing splits there. */
    @Test fun roomRepliesSayWhatTheyRanOn() {
        fun ran(harness: String, model: String) =
            JsonValue.of("botId" to "dev", "slug" to "dev", "name" to "Developer", "harness" to harness, "modelName" to model)
        val said = listOf(
            message("a", MessageRole.Assistant, listOf(text(0, "On it.")), at(7, 0, 0), bot("dev", "Developer")),
            message("b", MessageRole.Assistant, listOf(text(0, "Fixed.")), at(7, 0, 5), ran("Claude Code", "Opus 5.6")),
            message("c", MessageRole.Assistant, listOf(text(0, "Shipped.")), at(7, 0, 10), ran("Claude Code", "Opus 5.6")),
            message("d", MessageRole.Assistant, listOf(text(0, "Checked.")), at(7, 0, 15), ran("Alma", "Claude Opus 5.6")),
        )
        val rows = BotIMChat.rows(said, zone, room = true).filterNotNull()
        assertEquals(listOf(null, "Claude Code · Opus 5.6", "Claude Code · Opus 5.6", "Alma · Claude Opus 5.6"), rows.map { it.author?.ran })
        assertEquals(listOf(true, true, false, true), rows.map { it.head })
        assertEquals(listOf(true, false, false, false), BotIMChat.rows(said, zone).filterNotNull().map { it.head })
    }

    // The Mac's reminder to keep a promise, a compaction's summary and
    // indicator draw no bubble, as in the chat list: the nudge showed as the
    // user's own "[System: Your last message told the user…" (Discord: junjie).
    @Test fun machineRowsDrawNoBubble() {
        fun flagged(id: String, role: MessageRole, t: String, key: String) =
            ChatMessage(id, "t1", role, listOf(text(0, t)), MessageMetadata(JsonValue.of(key to true)), at(7, 0))
        val rows = BotIMChat.rows(
            listOf(
                flagged("n", MessageRole.User, "[System: Your last message told the user you would do something. Do it now…]", "personalNudge"),
                flagged("s", MessageRole.User, "Summary so far", "isCompactionSummary"),
                flagged("i", MessageRole.Assistant, "---\n**Context Compacted**", "isCompactionIndicator"),
                message("u", MessageRole.User, listOf(text(0, "hi")), at(7, 1)),
            ),
            zone,
        )
        assertEquals(listOf(null, null, null), rows.take(3))
        assertNotNull(rows[3])
    }

    // Startup recovery's envelope drew as the user's own bubble in a bot DM
    // (yetone, 12-22): marked rows and old unmarked ones both hide; the user
    // quoting it still draws.
    @Test fun recoveryEnvelopeDrawsNoBubble() {
        val envelope = "[System: The app was restarted while you were in the middle of a task. Your previous generation was interrupted.\n\nPlease review what you were doing and continue where you left off.]"
        val rows = BotIMChat.rows(
            listOf(
                ChatMessage(
                    "r", "t1", MessageRole.User, listOf(text(0, envelope)),
                    MessageMetadata(JsonValue.of("source" to "recovery", "automated" to true, "isRecoveryInjected" to true)), at(7, 0),
                ),
                message("o", MessageRole.User, listOf(text(0, "[System: The app was restarted mid-task. 1 interrupted subagent(s) were resumed]")), at(7, 0)),
                message("q", MessageRole.User, listOf(text(0, "why did I see [System: The app was restarted mid-task")), at(7, 1)),
            ),
            zone,
        )
        assertEquals(listOf(null, null), rows.take(2))
        assertNotNull(rows[2])
    }

    @Test fun aMessageWithAPictureIsShownEvenWithNoWords() {
        val m = message("a", MessageRole.Assistant, listOf(image(0)), at(7, 0), bot("luna", "Luna"))
        assertEquals("", BotIMChat.visibleText(m))
        assertEquals(1, BotIMChat.files(m).size)
        assertNotNull(BotIMChat.rows(listOf(m), zone)[0])
    }

    // A voice note a bot sent with no words is a bubble of its own, holding
    // its capsule (Discord: October).
    @Test fun aVoiceNoteIsShownEvenWithNoWords() {
        val voice = JsonValue.of("url" to "/api/gallery/cache/attachment-v1.m4a", "mediaType" to "audio/mp4", "durationMs" to 4000)
        val m = ChatMessage("v", "t1", MessageRole.Assistant, emptyList(), MessageMetadata(JsonValue.of("voice" to voice)), at(7, 0))
        assertNotNull(m.metadata.voice)
        assertNotNull(BotIMChat.rows(listOf(m), zone)[0])
    }

    @Test fun oneSendersMessagesWithinTwoMinutesAreOneRun() {
        val luna = bot("luna", "Luna")
        val rows = BotIMChat.rows(
            listOf(
                message("a", MessageRole.Assistant, listOf(text(0, "first")), at(7, 0), luna),
                message("b", MessageRole.Assistant, listOf(text(0, "second")), at(7, 1, 30), luna),
            ),
            zone,
        ).filterNotNull()
        assertEquals(2, rows.size)
        assertTrue(rows[0].head)
        assertTrue(!rows[0].tail)
        assertTrue(!rows[1].head)
        assertTrue(rows[1].tail)
        assertEquals(BotIMChat.GAP_IN_RUN, rows[1].gap)
    }

    @Test fun anotherSenderStartsANewRun() {
        val rows = BotIMChat.rows(
            listOf(
                message("a", MessageRole.Assistant, listOf(text(0, "hi")), at(7, 0), bot("luna", "Luna")),
                message("b", MessageRole.Assistant, listOf(text(0, "hey")), at(7, 0, 20), bot("nova", "Nova")),
            ),
            zone,
        ).filterNotNull()
        assertTrue(rows[1].head)
        assertEquals(BotIMChat.GAP_BETWEEN, rows[1].gap)
        assertTrue(rows[0].tail)
    }

    @Test fun theReadersOwnMessagesFormTheirOwnRun() {
        val rows = BotIMChat.rows(
            listOf(
                message("a", MessageRole.User, listOf(text(0, "one")), at(7, 0)),
                message("b", MessageRole.User, listOf(text(0, "two")), at(7, 0, 30)),
            ),
            zone,
        ).filterNotNull()
        assertTrue(rows[0].self)
        assertNull(rows[0].author)
        assertTrue(!rows[1].head)
    }

    @Test fun aPauseOfFiveMinutesEarnsATimeSeparator() {
        val luna = bot("luna", "Luna")
        val rows = BotIMChat.rows(
            listOf(
                message("a", MessageRole.Assistant, listOf(text(0, "first")), at(7, 0), luna),
                message("b", MessageRole.Assistant, listOf(text(0, "later")), at(7, 6), luna),
            ),
            zone,
        ).filterNotNull()
        // 07:00 and 07:06 UTC, read on a Shanghai phone.
        assertEquals("15:00", rows[0].stamp)
        assertEquals("15:06", rows[1].stamp)
        // A pause ends the run, however short the run's own gap was.
        assertTrue(rows[1].head)
        assertEquals(BotIMChat.GAP_BETWEEN, rows[1].gap)
    }

    @Test fun noSeparatorWithinFiveMinutes() {
        val luna = bot("luna", "Luna")
        val rows = BotIMChat.rows(
            listOf(
                message("a", MessageRole.Assistant, listOf(text(0, "first")), at(7, 0), luna),
                message("b", MessageRole.Assistant, listOf(text(0, "still here")), at(7, 4, 59), luna),
            ),
            zone,
        )
        assertEquals("15:00", rows[0]?.stamp)
        assertNull(rows[1]?.stamp)
    }

    @Test fun aNewDayEarnsATimeSeparator() {
        val luna = bot("luna", "Luna")
        val rows = BotIMChat.rows(
            listOf(
                message("a", MessageRole.Assistant, listOf(text(0, "night")), at(15, 59, day = 20), luna),
                message("b", MessageRole.Assistant, listOf(text(0, "morning")), at(16, 0, 30, day = 20), luna),
            ),
            zone,
        ).filterNotNull()
        // 15:59 and 16:00 UTC are 23:59 and 00:00 in Shanghai: the day turned.
        assertEquals("23:59", rows[0].stamp)
        assertEquals("00:00", rows[1].stamp)
        assertTrue(rows[1].head)
    }

    @Test fun aToolOnlyReplyBetweenTwoDoesNotBreakTheRun() {
        val luna = bot("luna", "Luna")
        val rows = BotIMChat.rows(
            listOf(
                message("a", MessageRole.Assistant, listOf(text(0, "one")), at(7, 0), luna),
                message("b", MessageRole.Assistant, listOf(tool(0)), at(7, 0, 40), luna),
                message("c", MessageRole.Assistant, listOf(text(0, "two")), at(7, 1, 20), luna),
            ),
            zone,
        )
        assertNull(rows[1])
        val drawn = rows.filterNotNull()
        assertEquals(2, drawn.size)
        assertTrue(!drawn[1].head)
        assertEquals(BotIMChat.GAP_IN_RUN, drawn[1].gap)
    }

    @Test fun theTightenedCornerLandsOnceOnARunsLastBubble() {
        val luna = bot("luna", "Luna")
        val rows = BotIMChat.rows(
            listOf(
                message("a", MessageRole.Assistant, listOf(text(0, "one")), at(7, 0), luna),
                message("b", MessageRole.Assistant, listOf(text(0, "two")), at(7, 0, 20), luna),
                message("c", MessageRole.Assistant, listOf(text(0, "three")), at(7, 0, 40), luna),
            ),
            zone,
        ).filterNotNull()
        assertEquals(listOf(false, false, true), rows.map { it.tail })
    }

    @Test fun systemNoticesDrawNoRow() {
        val rows = BotIMChat.rows(
            listOf(message("a", MessageRole.System, listOf(text(0, "room resumed")), at(7, 0))),
            zone,
        )
        assertNull(rows[0])
    }

    @Test fun theStampsClockIsTheReadersZone() {
        assertEquals("15:49", BotIMChat.stampLabel(Instant.parse("2026-12-21T07:49:00Z"), ZoneId.of("Asia/Shanghai")))
    }

    /** The capsule over the composer reads in Chinese too. */
    @Test fun theSpeakingCapsuleKeyIsTranslated() {
        val table = L10n.Table()
        for (f in listOf("zh-Hans.strings", "zh-Hans.android.strings")) {
            table.load(java.io.File("src/main/assets/l10n/$f").readText())
        }
        assertEquals("Luna 正在思考", table.lookup("Luna is thinking"))
        assertEquals("Luna 正在思考…", table.lookup("Luna is thinking…"))
    }

    /**
     * A bot's stock report as it reached a DM (X: @MindfulReturn): bold, a
     * pipe table, lists and a stray closing tag the model wrote at the end.
     * The bubble drew it as plain text, so every `**`, `|---|` and `</p>`
     * showed; it now goes through the chat's Markdown renderer, which drops
     * the tag.
     */
    private val stockReply = """
        哥，**10:29 实时**数据（盘中，非收盘）：

        | 股票 | 数量 | 成本价 | 现价 | 今日涨跌 | 市值 | 浮动盈亏 | 今日市值变动 |
        |---|---|---|---|---|---|---|---|
        | 300395 菲利华 | 2,200 | 66.32 | 65.48 | -0.67% | 144,056 | **-1,848（-1.27%）** | -968 |
        | 603986 兆易创新 | 700 | 229.35 | 222.74 | -1.32% | 155,918 | **-4,627（-2.88%）** | -2,058 |

        **汇总**
        - 持仓市值 **461,102**，成本 **472,604**，浮动亏损 **-11,502（-2.43%）**
        - 现金 **388,945.61**，净值 **850,047.61**

        **看盘一句**：三只芯片/材料票全在阴跌。

        </p>
    """.trimIndent()

    @Test fun aBotsMarkdownReplyReadsAsMarkdown() {
        assertTrue(BotIMChat.readsAsMarkdown(stockReply))
        assertTrue(BotIMChat.readsAsMarkdown("| a | b |\n|---|---|\n| 1 | 2 |"))
        assertTrue(BotIMChat.readsAsMarkdown("看看：\n- 一\n- 二"))
        assertTrue(BotIMChat.readsAsMarkdown("1. 先买\n2. 再卖"))
        // A reply whose only markup is the stray tag still goes through the
        // renderer, so the tag never shows.
        assertTrue(BotIMChat.readsAsMarkdown("好的，明天见\n\n</p>"))
        // Plain chat keeps the light bubble text (and its @mention chips).
        assertFalse(BotIMChat.readsAsMarkdown("@Alma 这张图是不是太宽"))
        assertFalse(BotIMChat.readsAsMarkdown("a<b 1 < 2 > 0, 3-4 天"))
        assertFalse(BotIMChat.readsAsMarkdown("好的 -1.27% 就这样"))

        val m = message("a", MessageRole.Assistant, listOf(text(0, stockReply)), at(2, 29), bot("trader", "盯盘"))
        val row = BotIMChat.rows(listOf(m), zone)[0]
        assertNotNull(row)
        assertFalse(row!!.self)
        assertTrue(row.text.endsWith("</p>"))
        assertTrue(BotIMChat.readsAsMarkdown(row.text))
    }

    /** A bubble is as wide as the main conversation's: 40dp clear beside a
     *  reply, 48 beside your own, and a room's face comes off the bubble,
     *  not off the edge (X: @zzzjjyxx; it was 72% of the column). */
    @Test fun aBubbleIsAsWideAsTheMainConversations() {
        val column = 411f - 32f
        assertEquals(339f, BotIMChat.bubbleMax(column, self = false, group = false), 0.01f)
        assertEquals(331f, BotIMChat.bubbleMax(column, self = true, group = false), 0.01f)
        assertEquals(331f, BotIMChat.bubbleMax(column, self = true, group = true), 0.01f)
        assertEquals(307f, BotIMChat.bubbleMax(column, self = false, group = true), 0.01f)
        // The herdr card is 40dp wider than the bubble: still in the column.
        assertTrue(BotIMChat.FACE + BotIMChat.FACE_GAP + BotIMChat.bubbleMax(column, false, true) + 40 <= column)
        assertEquals(0f, BotIMChat.bubbleMax(20f, self = false, group = true), 0f)
    }

    /** A reply ending in blank lines draws none: the bubble is as tall as
     *  its words (desktop drew two blank lines, yetone 2026-12-22), and the
     *  menu's Copy and Reply take the words alone. */
    @Test fun aReplysTrailingBlankLinesNeverReachTheBubble() {
        val m = message("a", MessageRole.Assistant, listOf(text(0, "Hey! It's past 1am — can't sleep? 😪\n\n")), at(1, 25), bot("designer", "Designer"))
        val row = BotIMChat.rows(listOf(m), zone).single()
        assertEquals("Hey! It's past 1am — can't sleep? 😪", row!!.text)
    }
}
