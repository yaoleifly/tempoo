package me.yetone.alma.support

import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import java.util.Locale

/**
 * The app's UI language — SwiftUI's `LocalizedStringKey`, done at render time.
 *
 * The app's strings are English literals, as on iOS, and the translations
 * are iOS's own: `assets/l10n/zh-Hans.strings` is a copy of
 * `ios-native/Alma/Resources/zh-Hans.lproj/Localizable.strings`, keyed by the
 * English text; `zh-Hans.android.strings` adds what only Android says. `ko.strings` and
 * `ko.android.strings` are the same in Korean.
 * Interpolated strings match the keys' `%@`/`%lld` slots ("3 chats" →
 * "%lld chats"), so call sites keep building their text with Kotlin
 * templates. `T` translates everything it draws, which covers the design
 * system's rows, headers, buttons and menus.
 *
 * Traditional Chinese has its own files (`zh-Hant.strings`,
 * `zh-Hant.android.strings`, in Taiwan's wording); a key they lack is read
 * from the Simplified ones. The Simplified Chinese written in the sources
 * (`if (zh) "…"`) goes through [zh], which reads `zh-Hant.inline.strings`.
 */
object L10n {
    const val KEY = "appLanguage"
    const val SYSTEM = "system"
    const val EN = "en"
    const val ZH = "zh-Hans"
    const val ZH_HANT = "zh-Hant"
    const val KO = "ko"

    /** What the picker offers, and the choice: one of them. */
    val CHOICES = listOf(SYSTEM, EN, ZH, ZH_HANT, KO)

    /** A choice's name, each language in its own. */
    fun title(choice: String): String = when (choice) { EN -> "English"; ZH -> "简体中文"; ZH_HANT -> "繁體中文"; KO -> "한국어"; else -> "System" }

    var choice by sharedStateOf(runCatching { Defaults.string(KEY) }.getOrNull() ?: SYSTEM)
        private set

    fun set(v: String) {
        choice = v
        Defaults.set(KEY, if (v == SYSTEM) null else v)
    }

    /** The UI's language, "en", "zh" or "ko": the choice, or the system's ("ja", "fr"… read in English). */
    val lang: String get() = when (choice) {
        ZH, ZH_HANT -> "zh"
        EN -> "en"
        KO -> "ko"
        else -> Locale.getDefault().language
    }

    val chinese: Boolean get() = lang == "zh"
    val korean: Boolean get() = lang == "ko"

    /** The Chinese is Traditional: the choice, or a system language
     *  written in it (Taiwan, Hong Kong, Macau). */
    val traditional: Boolean get() = when (choice) {
        ZH_HANT -> true
        SYSTEM -> isTraditional(Locale.getDefault())
        else -> false
    }

    /** `zh-Hant-*`, or a region that writes Traditional when no script is named. */
    internal fun isTraditional(l: Locale): Boolean = l.language == "zh" && when (l.script) {
        "Hant" -> true
        "" -> l.country == "TW" || l.country == "HK" || l.country == "MO"
        else -> false
    }

    /** The Chinese the UI is in, for dates and numbers. */
    val chineseLocale: Locale get() = if (traditional) Locale.TRADITIONAL_CHINESE else Locale.SIMPLIFIED_CHINESE

    /** `text` in the UI language; unchanged when English or untranslated. */
    fun tr(text: String): String {
        val words = when (lang) {
            "zh" -> if (traditional) hantWords else zhWords
            "ko" -> koWords
            else -> return text
        }
        if (text.isEmpty() || !text.any { it in 'A'..'Z' || it in 'a'..'z' }) return text
        return words.tr(text)
    }

    /**
     * Simplified Chinese written in the sources, in the Chinese the UI is in:
     * its Traditional form from `zh-Hant.inline.strings` (keyed by the
     * Simplified text, `%@` for an interpolated value), itself while the UI
     * is Simplified or the file has no such line.
     */
    fun zh(hans: String): String = if (hans.isEmpty() || !traditional) hans else inlineWords.tr(hans)

    /** The Traditional Chinese of an English key, when the UI is in it and has one. */
    fun hant(english: String): String? = if (traditional) hantWords.lookup(english) else null

    /** A format string's translation, for `String.format` call sites. */
    fun format(key: String, vararg args: Any?): String = tr(String.format(key, *args))

    private val zhWords = Words("zh-Hans.strings", "zh-Hans.android.strings")
    private val hantWords = Words("zh-Hant.strings", "zh-Hant.android.strings", fallback = zhWords)
    private val koWords = Words("ko.strings", "ko.android.strings")

    /** Its keys are whole strings of the app's own, so a short one ("%@ 个")
     *  is no risk of matching someone's title. */
    private val inlineWords = Words("zh-Hant.inline.strings", minLetters = 1)

    /** A language's files. One that can't be read (a unit test's JVM has no
     *  assets) is empty; the log call is guarded because `android.util.Log`
     *  throws there. */
    private class Words(vararg files: String, private val fallback: Words? = null, minLetters: Int = 4) {
        private val cache = HashMap<String, String>()
        private val table: Table by lazy {
            val t = Table()
            for (f in files) {
                runCatching { Platform.context.assets.open("l10n/$f").use { t.load(it.readBytes().toString(Charsets.UTF_8), minLetters) } }
                    .onFailure { runCatching { Log.app.error("l10n: couldn't read $f: ${it.message}") } }
            }
            t
        }

        fun lookup(text: String): String? = table.lookup(text)

        fun tr(text: String): String {
            cache[text]?.let { return it }
            val out = table.lookup(text) ?: fallback?.tr(text) ?: text
            if (cache.size > 4096) cache.clear()
            cache[text] = out
            return out
        }
    }

    private val blockCommentRe = Regex("/\\*.*?\\*/", RegexOption.DOT_MATCHES_ALL)

    internal class Table {
        private val exact = HashMap<String, String>()
        private class Pattern(val rx: Regex, val value: String, val words: Int)
        private val patterns = ArrayList<Pattern>()

        fun load(src: String, minLetters: Int = 4) {
            val body = src.replace(blockCommentRe, "")
            for (m in ENTRY.findAll(body)) add(unescape(m.groupValues[1]), unescape(m.groupValues[2]), minLetters)
            // "Every %lld minutes" before "Every %@", which would take the minutes for its slot.
            patterns.sortByDescending { it.words }
        }

        fun add(key: String, value: String, minLetters: Int = 4) {
            val k = norm(key)
            if (!SPEC.containsMatchIn(k)) { exact[k] = value; return }
            // A key that is mostly slots ("%@ · %@") would match anything.
            val words = SPEC.replace(k, "").count { it.isLetter() }
            if (words < minLetters) return
            val rx = StringBuilder("^")
            var last = 0
            var slot = 0
            val order = ArrayList<Int>()
            for (s in SPEC.findAll(k)) {
                rx.append(Regex.escape(k.substring(last, s.range.first)))
                rx.append("(.+?)")
                slot++
                order += s.groupValues[1].toIntOrNull() ?: slot
                last = s.range.last + 1
            }
            rx.append(Regex.escape(k.substring(last))).append("$")
            // The value's slots, positional ("%2$lld") or in order ("%@").
            var n = 0
            val v = SPEC.replace(value.replace("%%", "\u0000")) { s ->
                n++
                val idx = s.groupValues[1].toIntOrNull() ?: n
                "\u0001${idx}\u0002"
            }.replace("\u0000", "%")
            patterns += Pattern(Regex(rx.toString(), RegexOption.DOT_MATCHES_ALL), v, words)
        }

        fun lookup(text: String): String? {
            val k = norm(text)
            exact[k]?.let { return it }
            for (p in patterns) {
                val m = p.rx.matchEntire(k) ?: continue
                return SLOT.replace(p.value) { s -> m.groupValues.getOrNull(s.groupValues[1].toInt()) ?: "" }
            }
            return null
        }

        private fun norm(s: String) = s.replace('\u2019', '\'').replace('\u2018', '\'')

        companion object {
            private val ENTRY = Regex("\"((?:[^\"\\\\]|\\\\.)*)\"\\s*=\\s*\"((?:[^\"\\\\]|\\\\.)*)\"\\s*;")
            private val SPEC = Regex("%(?:(\\d+)\\$)?(?:lld|ld|lu|d|@|s|\\.?\\d*f)")
            private val SLOT = Regex("\u0001(\\d+)\u0002")

            private fun unescape(s: String): String {
                if ('\\' !in s) return s
                val b = StringBuilder()
                var i = 0
                while (i < s.length) {
                    val c = s[i]
                    if (c == '\\' && i + 1 < s.length) {
                        when (val e = s[i + 1]) {
                            'n' -> b.append('\n'); 't' -> b.append('\t')
                            else -> b.append(e)
                        }
                        i += 2
                    } else { b.append(c); i++ }
                }
                return b.toString()
            }
        }
    }
}
