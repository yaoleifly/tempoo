// The Terminal tab's typeface. The Mac's prompt is full of Nerd Font glyphs
// (git branch, folder, powerline arrows); Android ships no font that has
// them, so the app bundles a few patched monospace families and draws the
// prompt the way the Mac does. The system face is not offered: a bold
// prompt segment in it would box out on the Nerd Font glyphs.

package me.yetone.alma.artifacts

import android.content.Context
import android.graphics.Typeface
import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import androidx.compose.ui.text.font.Font
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.core.content.res.ResourcesCompat
import me.yetone.alma.R
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.sharedIntStateOf
import java.io.File
import java.util.concurrent.ConcurrentHashMap

enum class TerminalFont(val rawValue: String) {
    Jetbrains("jetbrains"), Hack("hack"), Cascadia("cascadia");

    val id: String get() = rawValue

    val title: String
        get() = when (this) {
            Jetbrains -> "JetBrains Mono"
            Hack -> "Hack"
            Cascadia -> "Cascadia Code"
        }

    /** The bundled regular face; the bold face sits next to it. */
    private val regularRes: Int
        get() = when (this) {
            Jetbrains -> R.font.jetbrainsmononerdfontmono_regular
            Hack -> R.font.hacknerdfontmono_regular
            Cascadia -> R.font.caskaydiacovenerdfontmono_regular
        }
    private val boldRes: Int
        get() = when (this) {
            Jetbrains -> R.font.jetbrainsmononerdfontmono_bold
            Hack -> R.font.hacknerdfontmono_bold
            Cascadia -> R.font.caskaydiacovenerdfontmono_bold
        }

    /**
     * The regular face with the [sample]'s characters only, 16 KB for 2.5 MB:
     * the picker shows every face, and unpacking the whole ones held its first
     * frame for 22 ms (postmortem 679). JetBrains Mono is stored, so mapped.
     */
    private val sampleRes: Int
        get() = when (this) {
            Jetbrains -> regularRes
            Hack -> R.font.hacknerdfontmono_sample
            Cascadia -> R.font.caskaydiacovenerdfontmono_sample
        }

    /** The family of the picker's [sample] line, and of nothing else. */
    val sampleFamily: FontFamily get() = FontFamily(Font(sampleRes, FontWeight.Normal))

    /** The family for Compose text. */
    val fontFamily: FontFamily
        get() {
            val regular = files[regularRes]; val bold = files[boldRes]
            return if (regular != null && bold != null) FontFamily(Font(regular, FontWeight.Normal), Font(bold, FontWeight.Bold))
            else FontFamily(Font(regularRes, FontWeight.Normal), Font(boldRes, FontWeight.Bold))
        }

    /** The regular face for the terminal's canvas renderer. */
    fun typeface(context: Context): Typeface = face(context, regularRes) ?: Typeface.MONOSPACE

    /** The bold face, for cells drawn bold. */
    fun boldTypeface(context: Context): Typeface = face(context, boldRes) ?: Typeface.create(Typeface.MONOSPACE, Typeface.BOLD)

    private fun face(context: Context, res: Int): Typeface? = try {
        files[res]?.let(Typeface::createFromFile) ?: ResourcesCompat.getFont(context, res)
    } catch (_: Throwable) {
        null
    }

    /**
     * Unpacks this face's two files, off the main thread. They are deflated in
     * the APK, and read from there Android keeps each whole, 2.5 MB of heap; a
     * file it maps. JetBrains Mono is mapped from the APK itself.
     */
    fun unpack(context: Context) {
        if (this == Jetbrains) return
        for (res in intArrayOf(regularRes, boldRes)) {
            if (files.containsKey(res)) continue
            runCatching {
                // The code cache is emptied by every update of the app, so a
                // file there is always this version's.
                val dir = File(context.codeCacheDir, "faces").apply { mkdirs() }
                val file = File(dir, context.resources.getResourceEntryName(res) + ".ttf")
                if (!file.exists()) {
                    val part = File.createTempFile("face", null, dir)
                    context.resources.openRawResource(res).use { from -> part.outputStream().use { from.copyTo(it) } }
                    if (!part.renameTo(file)) { part.delete(); return@runCatching }
                }
                files[res] = file
            }
        }
    }

    companion object {
        const val defaultsKey = "terminal.font"

        /** Bumped on every change (the `TerminalFont.changed` notification). */
        var changed by sharedIntStateOf(0)
            private set

        /** A prompt line with the glyphs a Nerd Font is for. */
        const val sample = "  main  ~/alma ❯ ls"

        /** The faces [unpack]ed so far, by resource. */
        private val files = ConcurrentHashMap<Int, File>()

        val allCases: List<TerminalFont> get() = entries

        fun fromRaw(raw: String?): TerminalFont? = entries.firstOrNull { it.rawValue == raw }

        var current: TerminalFont
            get() = fromRaw(Defaults.string(defaultsKey)) ?: Jetbrains
            set(newValue) {
                if (newValue == current) return
                Defaults.set(defaultsKey, newValue.rawValue)
                changed++
            }
    }
}
