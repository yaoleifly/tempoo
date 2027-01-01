package me.yetone.alma.networking

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Test

/** The list of what waits, pulled again after a lost link (postmortem/782). */
@OptIn(ExperimentalCoroutinesApi::class)
class PendingRefreshTest {
    private val refresh = PendingRefresh<String> { it }

    @Test fun aFailedAskIsTriedAgain() = runTest {
        var asked = 0
        var got: List<String>? = null
        refresh.run({ if (++asked < 3) null else listOf("q") }) { got = it }
        assertEquals(3, asked)
        assertEquals(listOf("q"), got)
    }

    @Test fun aListThatNeverComesTakesNothingAway() = runTest {
        var asked = 0
        var got: List<String>? = null
        refresh.run({ asked++; null }) { got = it }
        assertEquals(3, asked)
        assertEquals(null, got)
    }

    @Test fun whatWasSaidMeanwhileWinsOverTheOlderAnswer() = runTest {
        val answer = CompletableDeferred<List<String>?>()
        var got: List<String>? = null
        launch { refresh.run({ answer.await() }) { got = it } }
        runCurrent()
        refresh.shown("new")
        refresh.resolved("old")
        answer.complete(listOf("old", "still"))
        runCurrent()
        assertEquals(listOf("still", "new"), got)
    }

    @Test fun aSecondAskDuringTheFirstIsNotLost() = runTest {
        val answers = List(2) { CompletableDeferred<List<String>?>() }
        var asked = 0
        val got = ArrayList<List<String>>()
        launch { refresh.run({ answers[asked++].await() }) { got += it } }
        runCurrent()
        launch { refresh.run({ error("one at a time") }) { error("one at a time") } }
        runCurrent()
        answers[0].complete(listOf("a"))
        answers[1].complete(listOf("a", "b"))
        runCurrent()
        assertEquals(listOf(listOf("a"), listOf("a", "b")), got)
    }
}
