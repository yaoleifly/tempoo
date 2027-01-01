package me.yetone.alma.chat

import android.accessibilityservice.AccessibilityServiceInfo
import android.graphics.Rect
import android.os.SystemClock
import android.view.accessibility.AccessibilityNodeInfo
import androidx.activity.compose.setContent
import androidx.compose.runtime.CompositionLocalProvider
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AlmaActivity
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.networking.HandoffEvent
import me.yetone.alma.networking.PendingQuestion
import me.yetone.alma.networking.QuestionAnswer
import me.yetone.alma.networking.ThreadEvent
import me.yetone.alma.networking.UserQuestion
import me.yetone.alma.personal.LocalPersonalChat
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import java.time.Instant

/**
 * What a chat is asked can be answered in it: in a personal or a bot's chat,
 * under a tool name we don't know, and once only where the step is drawn too
 * (postmortem/782).
 */
@RunWith(AndroidJUnit4::class)
class QuestionOverComposerTest {
    private val automation by lazy {
        InstrumentationRegistry.getInstrumentation().uiAutomation.also { a ->
            a.serviceInfo = a.serviceInfo.apply { flags = flags or AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS }
        }
    }

    @Test fun inAChatThatDrawsNoSteps() = check("personal", personal = true, tool = "AskUserQuestion", call = "c1")

    @Test fun anAgentsQuestionUnderAnotherName() = check("agent", personal = false, tool = "ask_question", call = "not-here")

    @Test fun anOrdinaryChatsQuestionOnce() = check("chat", personal = false, tool = "AskUserQuestion", call = "c1")

    /** Longer than the screen: it scrolls inside, Submit stays in reach. */
    @Test fun aLongOneStaysOnTheScreen() = check("long", personal = true, tool = "AskUserQuestion", call = "c1", count = 12)

    @Test fun whatWasWrittenIsKeptUntilTheQuestionIsOver() {
        InstrumentationRegistry.getInstrumentation().runOnMainSync {
            val app = AppModel()
            val q = question("t", null, 2)
            app.seedQuestionsForTesting(listOf(q))
            assertEquals(2, app.questionDraft(q).size)
            app.keepQuestionDraft(listOf(QuestionAnswer(listOf("Osaka")), QuestionAnswer()), q.requestId)
            assertEquals(listOf("Osaka"), app.questionDraft(q)[0].selected)
            app.handleQuestion(HandoffEvent.Resolved(q.requestId))
            assertTrue(app.composerQuestions("t", false).isEmpty())
            assertTrue(app.questionDraft(q).none { it.isAnswered })
        }
    }

    private fun question(thread: String, call: String?, count: Int) = PendingQuestion(
        "r1", thread, call, "acp",
        List(count) { i ->
            UserQuestion(i, "City", "Which city is stop $i?", false, true, false, listOf(UserQuestion.Option("Kyoto", null), UserQuestion.Option("Osaka", null)))
        },
    )

    private fun check(id: String, personal: Boolean, tool: String, call: String, count: Int = 1) {
        val app = AppModel()
        val model = ThreadModel.draft(id, null, app, lazy = true)
        fun add(m: String, role: String, parts: String) = model.handle(
            ThreadEvent.local(
                "message_added",
                JsonValue.parse("""{"id":"$m","threadId":"$id","createdAt":"${Instant.now()}","metadata":{},"message":{"role":"$role","parts":$parts}}""")!!,
            ),
        )
        add("u", "user", """[{"type":"text","text":"Plan a trip","state":"done"}]""")
        add("a", "assistant", """[{"type":"tool-$tool","toolCallId":"c1","state":"input-available","input":{"questions":[]}}]""")
        model.handle(ThreadEvent.local("thread_generating", JsonValue.parse("""{"isGenerating":true}""")!!))
        app.seedQuestionsForTesting(listOf(question(id, call, count)))
        ActivityScenario.launch(AlmaActivity::class.java).use { scenario ->
            scenario.onActivity { a ->
                a.setContent {
                    CompositionLocalProvider(LocalApp provides app, LocalPersonalChat provides personal) { ProvideGlass { ChatView(app, model) } }
                }
            }
            val end = SystemClock.uptimeMillis() + 15_000
            while (texts("Submit").isEmpty() && SystemClock.uptimeMillis() < end) Thread.sleep(200)
            Thread.sleep(2500)
            val submit = texts("Submit")
            val first = texts("Which city is stop 0?")
            val composer = all { it.isEditable }.maxByOrNull { it.top }
            println("QUESTION $id submit=${submit.map { it.toShortString() }} first=${first.map { it.toShortString() }} field=${composer?.toShortString()}")
            assertEquals("one card", 1, submit.size)
            assertEquals("the question is in it", 1, first.size)
            assertTrue("over the composer", submit[0].bottom < composer!!.top)
            val density = InstrumentationRegistry.getInstrumentation().targetContext.resources.displayMetrics.density
            assertTrue("clear of the header", first[0].top > 54 * density)
            scenario.onActivity { app.handleQuestion(HandoffEvent.Resolved("r1")) }
            Thread.sleep(800)
            assertTrue("gone once answered", texts("Submit").isEmpty())
        }
    }

    private fun texts(words: String) = all { it.text?.toString() == words }

    private fun all(match: (AccessibilityNodeInfo) -> Boolean): List<Rect> {
        val out = ArrayList<Rect>()
        fun walk(n: AccessibilityNodeInfo?, d: Int) {
            if (n == null || d > 50) return
            if (match(n)) out.add(Rect().also(n::getBoundsInScreen))
            for (c in 0 until n.childCount) walk(n.getChild(c), d + 1)
        }
        if (android.os.Build.VERSION.SDK_INT >= 34) automation.clearCache()
        automation.windows.forEach { walk(it.root, 0) }
        return out
    }
}
