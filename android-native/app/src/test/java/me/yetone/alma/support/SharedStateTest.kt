package me.yetone.alma.support

import androidx.compose.runtime.MutableState
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.snapshots.Snapshot
import java.io.File
import java.net.URLClassLoader
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * An object's state is made by whoever touches the object first. When that is
 * a background thread and a composition is already running, the composition
 * must still be able to read it (postmortem/452).
 */
class SharedStateTest {
    private fun <T> onAnotherThread(work: () -> T): T {
        var got: Result<T>? = null
        Thread { got = runCatching(work) }.apply { start(); join() }
        return got!!.getOrThrow()
    }

    /** [read] as a composition that began before [make] ran elsewhere. */
    private fun <S, T> readEarlier(make: () -> S, read: (S) -> T): T {
        val composition = Snapshot.takeSnapshot()
        try {
            val made = onAnotherThread(make)
            return composition.enter { read(made) }
        } finally {
            composition.dispose()
        }
    }

    @Test
    fun `a plain state made on another thread cannot be read by a running composition`() {
        assertThrows(IllegalStateException::class.java) {
            readEarlier<MutableState<Int>, Int>({ mutableStateOf(1) }) { it.value }
        }
    }

    @Test
    fun `every shared state can`() {
        assertEquals(1, readEarlier({ sharedStateOf(1) }) { it.value })
        assertEquals(2, readEarlier({ sharedIntStateOf(2) }) { it.intValue })
        assertEquals(3L, readEarlier({ sharedLongStateOf(3) }) { it.longValue })
        assertEquals(0, readEarlier({ sharedStateListOf<Int>() }) { it.size })
        assertEquals(null, readEarlier({ sharedStateMapOf<String, Int>() }) { it["a"] })
    }

    @Test
    fun `a shared state is written and read as any other`() {
        val s = sharedStateOf("a")
        s.value = "b"
        assertEquals("b", s.value)
        assertEquals("b", onAnotherThread { s.value })
        val inside = Snapshot.takeMutableSnapshot()
        val made = inside.enter { sharedStateOf(1).also { it.value = 2 } }
        inside.apply().check()
        inside.dispose()
        assertEquals(2, made.value)
        val watching = Snapshot.takeSnapshot()
        val readOnly = watching.enter { sharedStateOf(4) }
        watching.dispose()
        assertEquals(4, readOnly.value)
    }

    /** Fresh copies of the app's classes, so its objects are built again. */
    private class Fresh : URLClassLoader(
        System.getProperty("java.class.path").split(File.pathSeparator).map { File(it).toURI().toURL() }.toTypedArray(),
        SharedStateTest::class.java.classLoader,
    ) {
        override fun loadClass(name: String, resolve: Boolean): Class<*> {
            if (!name.startsWith("me.yetone.alma.")) return super.loadClass(name, resolve)
            return synchronized(this) { findLoadedClass(name) ?: findClass(name) }
        }
    }

    /** What the finger-down read-ahead (ThreadCache.ready) builds on its own
     *  thread, read by the chat being composed at that moment. */
    @Test
    fun `the objects a read-ahead builds are readable by the chat on screen`() {
        for ((name, getters) in listOf(
            "me.yetone.alma.chat.Christmas" to listOf("getSnow"),
            "me.yetone.alma.chat.LiveTranslator" to listOf("getMode", "getTranslationFirst", "getSource", "getTarget", "getModel"),
        )) {
            readEarlier({ Class.forName(name, true, Fresh()) }) { c ->
                val it = c.getField("INSTANCE").get(null)
                for (g in getters) c.getMethod(g).invoke(it)
            }
        }
    }

    /** An `object` (or a file) holds its state with sharedStateOf. */
    @Test
    fun `no object holds a plain state`() {
        val src = generateSequence(File("").absoluteFile) { it.parentFile }
            .flatMap { sequenceOf(File(it, "src/main/java/me/yetone/alma"), File(it, "app/src/main/java/me/yetone/alma")) }
            .first { it.isDirectory }
        val plain = Regex("""\bmutable(State|IntState|LongState|FloatState|DoubleState)Of\b|\bmutableState(List|Map|Set)Of\b""")
        val holder = Regex("""^(?:@\w+(?:\([^)]*\))?\s+)*(?:(?:private|internal|public|data|open|abstract|sealed|inner|enum|companion|value|fun) )*(object|class|interface)\b""")
        val function = Regex("""^(?:@\w+(?:\([^)]*\))?\s+)*(?:(?:private|internal|public|override|suspend|inline|open|operator|infix|tailrec|protected) )*fun\b""")
        val found = mutableListOf<String>()
        src.walkTopDown().filter { it.extension == "kt" && it.name != "SharedState.kt" }.forEach { file ->
            val open = ArrayDeque<Pair<Int, String>>()
            file.readLines().forEachIndexed { i, line ->
                val s = line.trim()
                if (s.isEmpty() || s.startsWith("//") || s.startsWith("*") || s.startsWith("/*") || s.startsWith("import ")) return@forEachIndexed
                val indent = line.length - line.trimStart().length
                while (open.isNotEmpty() && indent <= open.last().first && s[0] !in ")}") open.removeLast()
                val kind = holder.find(s)?.groupValues?.get(1) ?: if (function.containsMatchIn(s)) "fun" else null
                if (kind != null) open.addLast(indent to kind)
                val inner = open.lastOrNull()?.second
                if (plain.containsMatchIn(s) && (inner == null || inner == "object")) found += "${file.name}:${i + 1} $s"
            }
        }
        assertTrue("Use sharedStateOf (support/SharedState.kt) for these:\n" + found.joinToString("\n"), found.isEmpty())
    }
}
