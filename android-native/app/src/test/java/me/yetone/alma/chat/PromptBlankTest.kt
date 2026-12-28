package me.yetone.alma.chat

import androidx.compose.ui.text.TextRange
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/** A picked prompt with a {{blank}} waits in the field with the first one
 *  selected; one without is sent as before (Discord: IceCodeNew). As on iOS. */
class PromptBlankTest {
    @Test fun theFirstBlankIsFound() {
        val t = "fix {{file}} on {{branch}}"
        assertEquals(TextRange(4, 12), PromptBlank.first(t, t))
    }

    /** The field counts UTF-16 units: the emoji are two and eleven, each of
     *  the Chinese characters one. */
    @Test fun emojiAndChineseBeforeTheBlank() {
        val t = "😀👨‍👩‍👧‍👦清理 {{branch name}} 分支"
        assertEquals(TextRange(16, 31), PromptBlank.first(t, t))
        val typed = "请🙏 清理 {{分支}}"
        val r = PromptBlank.first("清理 {{分支}}", typed)!!
        assertEquals("{{分支}}", typed.substring(r.start, r.end))
    }

    @Test fun aBlankTypedBeforeThePromptIsNotItsOwn() {
        assertEquals(TextRange(12, 19), PromptBlank.first("b {{two}}\n", "a {{one}} b {{two}}\n"))
    }

    @Test fun whatIsNoBlank() {
        for (t in listOf("", "  \n", "no blank", "{{}}", "{one}", "{{a\nb}}", "{{" + "x".repeat(81) + "}}")) {
            assertNull(t, PromptBlank.first(t, t))
        }
        assertNull(PromptBlank.first("{{a}}", "something else"))
    }

    @Test fun aPickedPromptTakesTheRunsPlace() {
        val at = ComposerTrigger.detect("please /rev")!!
        val waits = PickedPrompt(PromptInfo("1", "n", "review {{file}}"), "please /rev now", at)
        assertEquals("please review {{file}} now", waits.text)
        assertEquals(TextRange(14, 22), waits.blank?.range)
        val twice = PickedPrompt(PromptInfo("1", "n", "review {{file}}"), "/rev review {{file}}", ComposerTrigger.Slash("rev", 0))
        assertEquals("the one just picked", TextRange(7, 15), twice.blank?.range)
        val sent = PickedPrompt(PromptInfo("2", "n", "review the diff"), "please /rev", at)
        assertEquals("please review the diff", sent.text)
        assertNull("without a blank it is sent", sent.blank)
    }

    /** Picked inside a draft, one without a blank isn't sent with the rest
     *  of the draft unfinished: it waits, and the next blank is selected. */
    @Test fun aPromptPickedInsideADraftWaits() {
        val tidy = PromptInfo("1", "n", "Tidy the diff")
        val at = ComposerTrigger.Slash("ti", 7)
        val next = PickedPrompt(tidy, "Review /ti on {{branch}} by {{day}}", at)
        assertEquals("Review Tidy the diff on {{branch}} by {{day}}", next.text)
        assertEquals(next.text, next.blank?.text)
        assertEquals("{{branch}}", next.text.substring(next.blank!!.range.start, next.blank!!.range.end))
        val caret = PickedPrompt(tidy, "Review /ti now", at)
        assertEquals("Review Tidy the diff now", caret.text)
        assertEquals("after the prompt", TextRange(20), caret.blank?.range)
        // A reference in it is a chip, as in any text that waits.
        val chip = PickedPrompt(PromptInfo("2", "n", "Compare @[main.go](alma://file/m)"), "/ti\n{{file}}", ComposerTrigger.Slash("ti", 0))
        assertEquals("Compare @main.go\n{{file}}", chip.text)
        assertEquals(listOf("main.go"), chip.references.map { it.label })
        assertEquals(TextRange(17, 25), chip.blank?.range)
    }

    /** The caret stops behind a prompt that ends in a "/" or "@" word: that
     *  is no list being asked for. */
    @Test fun aPromptsOwnLastWordOpensNoList() {
        fun run(content: String, tail: String = " now") =
            PickedPrompt(PromptInfo("1", "n", content), "fix /ti" + tail, ComposerTrigger.Slash("ti", 4)).run
        assertEquals(ComposerTrigger.Slash("review", 13), run("Then run /review"))
        assertEquals(ComposerTrigger.At("alice about it", 8), run("Ask @alice about it"))
        assertNull(run("Tidy the diff"))
        assertNull("a blank is selected", run("Then run /review", " {{file}}"))
        assertNull("sent", run("Then run /review", ""))
    }

    /** Its references are chips; the selection is for the text with them. */
    @Test fun aPickedPromptsReferences() {
        val picked = PickedPrompt(PromptInfo("1", "n", "Compare @[main.go](alma://file/m) with {{file}}"), "/", ComposerTrigger.Slash("", 0))
        assertEquals("Compare @main.go with {{file}}", picked.text)
        assertEquals(listOf("main.go"), picked.references.map { it.label })
        assertEquals("{{file}}", picked.text.substring(picked.blank!!.range.start, picked.blank!!.range.end))
    }

    /** As on the desktop (cmpSlashJoinTail). */
    @Test fun whatFollowsAPickStays() {
        assertEquals("ask " to " briefly", ComposerTrigger.At("no", 4).around("ask @no briefly"))
        assertEquals("a b", ComposerTrigger.join("a ", " b"))
        assertEquals("a b", ComposerTrigger.join("a", "b"))
        assertEquals("a\nb", ComposerTrigger.join("a", "\nb"))
        assertEquals("b", ComposerTrigger.join("", "b"))
        assertEquals("a ", ComposerTrigger.join("a ", ""))
    }

    /** The caret goes to the head's length: past the line break if the
     *  pick's space were dropped there. */
    @Test fun aPickAtTheEndOfALineKeepsItsSpace() {
        assertEquals("a \nb", ComposerTrigger.join("a ", "\nb"))
        assertEquals("a \r\nb", ComposerTrigger.join("a ", "\r\nb"))
        assertEquals("a\tb", ComposerTrigger.join("a ", "\tb"))
    }

    /** Picking a skill turns it on or off, so its token goes wherever it
     *  stands: added again, the text would show a skill that is off. */
    @Test fun aPickedSkillsTokenIsFoundOnBothSidesOfTheCaret() {
        val skill = SkillInfo("d", "design", "", true)
        fun pick(draft: String, start: Int): String {
            val (head, tail) = ComposerTrigger.Slash("des", start).around(draft)
            val (before, after) = ComposerSkills.toggle(skill, head, tail)
            return ComposerTrigger.join(before, after)
        }
        assertEquals("fix the page", pick("/des <design> fix the page", 0))
        assertEquals("fix the page", pick("fix /des the <design> page", 4))
        assertEquals("fix the page", pick("<design> fix /des the page", 13))
        assertEquals("fix <design> the page", pick("fix /des the page", 4))
        assertEquals("<design> ", pick("/des", 0))
        // Only the token and one space go, not line breaks or indents.
        assertEquals("look\nfix it", pick("/des look\n<design> fix it", 0))
        assertEquals("look\r\nfix it", pick("/des look\r\n<design> fix it", 0))
        assertEquals("fix\n    a  = 1", pick("/des <design> fix\n    a  = 1", 0))
        assertEquals("    a\n    b", pick("    a <design>\n    /des b", 19))
        assertEquals("a b", pick("/des a <design> <design> b", 0))
        assertEquals("if x:\n\ty", pick("/des if x:\n\t<design> y", 0))
    }
}
