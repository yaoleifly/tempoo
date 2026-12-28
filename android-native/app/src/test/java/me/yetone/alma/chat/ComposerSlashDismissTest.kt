package me.yetone.alma.chat

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/**
 * Discord (flyingcrp): the "/" list could only be got rid of by deleting
 * the "/". A closed list stays closed while the same "/" is typed after,
 * and a fresh "/" opens it again. As on iOS (ComposerSlashDismissTests).
 */
class ComposerSlashDismissTest {
    @Test fun opensForASlashNobodyClosed() {
        val (trigger, closed) = ComposerTrigger.open("/", null)
        assertEquals(ComposerTrigger.Slash("", 0), trigger)
        assertNull(closed)
    }

    @Test fun closedSlashStaysClosedWhileTypingOn() {
        assertNull(ComposerTrigger.open("/", 0).first)
        val (trigger, closed) = ComposerTrigger.open("/hello", 0)
        assertNull(trigger)
        assertEquals(0, closed)
    }

    @Test fun deletingTheSlashForgetsItSoAFreshOneOpens() {
        val (trigger, closed) = ComposerTrigger.open("", 0)
        assertNull(trigger)
        assertNull(closed)
        assertEquals(ComposerTrigger.Slash("", 0), ComposerTrigger.open("/", closed).first)
    }

    @Test fun aNewSlashLaterInTheDraftOpens() {
        assertEquals(ComposerTrigger.Slash("", 3), ComposerTrigger.open("/x /", 0).first)
    }

    @Test fun anAtRunIsNotAffected() {
        assertEquals(ComposerTrigger.At("ab", 0), ComposerTrigger.open("@ab", 0).first)
    }

    @Test fun aClosedAtStaysClosedWhileTypingOn() {
        fun read(text: String, closed: Int?, labels: List<String> = emptyList()) =
            ComposerTrigger.openAt(ComposerTrigger.detect(text), closed, labels)
        assertEquals(ComposerTrigger.At("al", 4), read("ask @al", null).first)
        var closed: Int? = 4
        for (typed in listOf("ask @al", "ask @ali", "ask @alic", "ask @alic ")) {
            val now = read(typed, closed)
            assertNull(typed, now.first)
            closed = now.second
        }
        assertNull("forgotten with the @", read("ask ", closed).second)
        assertEquals(ComposerTrigger.At("", 8), read("ask @al @", closed).first)
        // A picked reference opens nothing, until its label is cut short.
        val picked = read("ask @main.go ", 4, listOf("main.go"))
        assertNull(picked.first)
        assertEquals(ComposerTrigger.At("main.g", 4), read("ask @main.g", picked.second).first)
    }
}
