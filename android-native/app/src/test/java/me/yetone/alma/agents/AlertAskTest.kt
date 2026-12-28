package me.yetone.alma.agents

import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

/** What a notification says a blocked agent waits for, and what its Allow
 *  and Deny answer. */
class AlertAskTest {
    private val repo: File = generateSequence(File("").absoluteFile) { it.parentFile }
        .first { File(it, "server-go/internal/herdr/testdata/alertask-screens.json").isFile }

    private fun screen(file: String) = File(repo, "desktop-native/internal/herdr/testdata/$file").readText()

    private fun parsedJson(text: String): JsonValue = JsonValue.parse(text)!!

    private fun rows(name: String): List<JsonValue> {
        val all = parsedJson(File(repo, "server-go/internal/herdr/testdata/$name").readText())
        return ((all as? JsonValue.Arr) ?: all["cases"] as JsonValue.Arr).value
    }

    /** The words the computer pushes for the same screens. */
    @Test
    fun realScreensReadAsOnTheComputer() {
        val all = rows("alertask-screens.json")
        assertTrue(all.size > 20)
        for (r in all) {
            val file = r["file"]!!.string!!
            assertEquals(file, r["ask"]!!.string, AlertAsk.of(screen(file)))
        }
    }

    @Test
    fun askedCasesReadAsOnTheComputer() {
        val cases = rows("alert-cases.json").filter { it["name"]?.string.orEmpty().startsWith("ask: ") }
        val golden = File(repo, "server-go/internal/herdr/testdata/alert-golden.jsonl").readLines()
            .filter { it.isNotBlank() }.map { parsedJson(it) }.associateBy { it["name"]?.string }
        assertTrue(cases.size > 8)
        for (c in cases) {
            val name = c["name"]!!.string!!
            assertEquals(name, golden[name]?.get("ask")?.string, AlertAsk.of(c["screen"]!!.string!!))
        }
    }

    /** A push with buttons carries a screen this app finds both answers on. */
    @Test
    fun pushedScreensCanBeAnswered() {
        var n = 0
        for (line in File(repo, "server-go/internal/herdr/testdata/alert-golden.jsonl").readLines()) {
            if (line.isBlank()) continue
            val g = parsedJson(line)
            val name = g["name"]?.string.orEmpty()
            if (!name.startsWith("ask: ")) continue
            val sent = g["out"]?.get("screen")?.string ?: continue
            val p = PendingPrompt.parse(sent)
            assertNotNull(name, p)
            assertNotNull(name, AgentNotifications.notificationKeys(true, p!!, p))
            assertNotNull(name, AgentNotifications.notificationKeys(false, p, p))
            n++
        }
        assertTrue("$n", n > 8)
    }

    private fun same(seen: String, now: String): Boolean =
        PendingPrompt.sameAsk(PendingPrompt.parse(seen)!!, seen, PendingPrompt.parse(now)!!, now)

    @Test
    fun anAnswerIsForTheCommandTheNotificationShowed() {
        val claude = { command: String, what: String ->
            "● Working on it\n\n" + "─".repeat(60) + "\n Bash command\n\n   $command\n   $what\n\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n\n Esc to cancel · Tab to amend"
        }
        val build = claude("rm -rf build", "Remove the old build")
        assertTrue(same(build, build))
        assertTrue(same(build.substringAfter("─\n"), "earlier rows\n$build"))
        assertFalse(same(build, claude("git push --force", "Publish the fix")))
        assertTrue(same(build, build.replace("❯ 1. Yes", "  1. Yes").replace("  2. No", "❯ 2. No")))

        val edit = { line: String -> " Edit file\n a.txt\n╌╌╌╌╌╌\n 1 -old\n 1 +$line\n╌╌╌╌╌╌\n Do you want to make this edit to a.txt?\n ❯ 1. Yes\n   2. No\n\n Esc to cancel" }
        assertTrue(same(edit("new"), edit("new")))
        assertFalse(same(edit("new"), edit("something else")))

        val run = screen("codex-screens/approve-run.txt")
        assertTrue(same(run, "• Ran ls\n\n$run"))
        assertFalse(same(run, run.replace("rm -rf build", "rm -rf ~")))
    }

    @Test
    fun aScreenThatAsksNothingHasNoWords() {
        assertNull(AlertAsk.of("❯ \n"))
        assertNull(AlertAsk.of(""))
    }
}
