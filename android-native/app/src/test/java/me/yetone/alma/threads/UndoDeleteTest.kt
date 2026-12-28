package me.yetone.alma.threads

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** A chat swiped away is off the list at once and deleted only when Undo is gone. */
@OptIn(ExperimentalCoroutinesApi::class)
class UndoDeleteTest {
    @Test fun theChatGoesAtOnceAndIsDeletedAfterTheUndo() = runTest {
        val erased = mutableListOf<Set<String>>()
        val u = UndoDelete(this) { erased += it }
        u.delete(setOf("a"))
        assertEquals(setOf("a"), u.gone)
        assertEquals("Chat deleted", u.note?.text)
        advanceTimeBy(UndoDelete.KEEPS - 1); runCurrent()
        assertTrue(erased.isEmpty())
        advanceTimeBy(2); runCurrent()
        assertEquals(listOf(setOf("a")), erased)
        assertNull(u.note)
        assertTrue(u.gone.isEmpty())
    }

    @Test fun undoBringsItBackAndNothingIsDeleted() = runTest {
        val erased = mutableListOf<Set<String>>()
        val u = UndoDelete(this) { erased += it }
        u.delete(setOf("a", "b"))
        assertEquals("2 chats deleted", u.note?.text)
        u.note!!.undo!!()
        assertTrue(u.gone.isEmpty())
        assertNull(u.note)
        advanceTimeBy(60_000); runCurrent()
        assertTrue(erased.isEmpty())
    }

    @Test fun aSecondDeleteEndsTheFirstOnesUndo() = runTest {
        val erased = mutableListOf<Set<String>>()
        val u = UndoDelete(this) { erased += it }
        u.delete(setOf("a"))
        val first = u.note!!
        advanceTimeBy(1_000)
        u.delete(setOf("b"))
        assertEquals(listOf(setOf("a")), erased)
        // The first note's button, pressed as it left, takes nothing back.
        first.undo!!()
        assertNotNull(u.note)
        assertTrue("b" in u.gone)
        advanceTimeBy(UndoDelete.KEEPS + 1); runCurrent()
        assertEquals(listOf(setOf("a"), setOf("b")), erased)
    }

    // The computer answers late: the row must not come back in between.
    @Test fun itStaysOffTheListUntilTheComputerAnswered() = runTest {
        val answer = CompletableDeferred<Unit>()
        val u = UndoDelete(this) { answer.await() }
        u.delete(setOf("a"))
        u.settle()
        assertEquals(setOf("a"), u.gone)
        assertNull(u.note)
        answer.complete(Unit); runCurrent()
        assertTrue(u.gone.isEmpty())
    }
}
