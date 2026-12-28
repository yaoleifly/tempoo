// A blank in a saved prompt, to fill in when it is used:
// "清理 {{branch name}} 分支". The desktop's rule (cmpPromptSlotAt). iOS:
// Chat/PromptBlank.swift.

package me.yetone.alma.chat

import androidx.compose.ui.text.TextRange

object PromptBlank {
    // Android's regex engine (ICU) rejects a bare "}", which the JVM's takes.
    private val blank = Regex("""\{\{[^\{\}\n]{1,80}\}\}""")

    /** The first blank of the [prompt] just put into [text]. The prompt is
     *  looked for from the end: a blank typed before it isn't its own. */
    fun first(prompt: String, text: String): TextRange? {
        val body = prompt.trim()
        if (body.isEmpty() || !blank.containsMatchIn(body)) return null
        val at = text.lastIndexOf(body)
        if (at < 0) return null
        val found = blank.find(text, at) ?: return null
        return TextRange(found.range.first, found.range.last + 1)
    }
}

/** Something in it is still to be filled in: picked, it waits in the field
 *  rather than being sent. */
val PromptInfo.hasBlank: Boolean get() = PromptBlank.first(content, content) != null

/** A selection asked of a composer's field along with the text it is for.
 *  Each is its own, so the same prompt picked twice still selects. */
class FieldSelection(val text: String, val range: TextRange) {
    companion object {
        /** The first blank of a [prompt] just put into [text]; null without one. */
        fun ofBlank(prompt: String, text: String): FieldSelection? =
            PromptBlank.first(prompt, text)?.let { FieldSelection(text, it) }
    }
}

/** A saved [prompt] put into the [draft] in place of the "/" run. */
class PickedPrompt(prompt: PromptInfo, draft: String, trigger: ComposerTrigger) {
    val text: String
    val references: List<ComposerReferenceToken>

    /** Where to go on in the field: the prompt's first blank; without one,
     *  the next blank after it or the end of the prompt. Null when nothing
     *  follows a prompt without a blank: it is sent. */
    val blank: FieldSelection?

    /** The `/` or `@` the prompt ends in, with the caret behind it. Nobody
     *  typed it, so it opens no list. */
    val run: ComposerTrigger?

    init {
        val (head, tail) = trigger.around(draft)
        // References become chips here, not in the composer's textChanged:
        // that would change the text again, and the caret would go to its end.
        val waits = prompt.hasBlank || tail.isNotEmpty()
        val (plain, refs) = if (waits) ComposerReferences.unmaterialize(prompt.content) else prompt.content to emptyList()
        text = ComposerTrigger.join(head + plain, tail)
        references = refs
        // Not in the tail: the same prompt may be there already.
        val own = PromptBlank.first(plain, head + plain)
        val next = PromptBlank.first(tail, tail)
        val at = text.length - tail.length
        blank = when {
            own != null -> FieldSelection(text, own)
            !waits -> null
            next != null -> FieldSelection(text, TextRange(at + next.start, at + next.end))
            else -> FieldSelection(text, TextRange((head + plain).length))
        }
        run = if (blank?.range?.collapsed == true) ComposerTrigger.detect(head + plain) else null
    }
}
