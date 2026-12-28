package me.yetone.alma.design

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** A page that gives its place to another (postmortem/629): which are drawn. */
class HandOverTest {
    @Test fun thePageThatGoesIsRightUnderTheOneThatComes() {
        val path = NavPath(listOf("home", "new"))
        path.handOver("new", "chat")
        assertEquals(listOf("home", "chat"), path.ids)
        assertTrue(path.cut)
        assertEquals(listOf("home", "new", "chat"), HandOver.layers(path.ids, path.handOver))
    }

    @Test fun onlyWhileItHasItsPlaceOnTop() {
        val over = HandOver("new", "chat")
        // Not swapped yet, another page on top by now, or nothing of the kind.
        assertEquals(listOf("home", "new"), HandOver.layers(listOf("home", "new"), over))
        assertEquals(listOf("home", "chat", "file"), HandOver.layers(listOf("home", "chat", "file"), over))
        assertEquals(listOf("home", "chat"), HandOver.layers(listOf("home", "chat"), null))
        assertEquals(emptyList<String>(), HandOver.layers(emptyList(), over))
    }

    @Test fun besideTheListItIsTheWindowsOwn() {
        val root = NavPath(listOf("home", "new"))
        val list = SidebarPath(root, listOf("home")) {}
        list.handOver("new", "chat")
        assertEquals(listOf("home", "chat"), root.ids)
        assertEquals("new", root.handOver?.from)
        list.handOver = null
        assertNull(root.handOver)
    }
}
