package me.yetone.alma.agents

import me.yetone.alma.chat.ChatFileParts
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Test
import java.io.File

/** The files an agent's `alma send` calls sent: server-go/internal/herdr/sent_test.go's table, read on the phone. */
class HerdrSentTest {
    @Test fun sentFiles() {
        for ((cmd, want) in listOf(
            """alma send file "/tmp/a b.pdf" "cap"""" to listOf("/tmp/a b.pdf"),
            """alma send photo /tmp/x.png && alma send file '/tmp/y.zip'""" to listOf("/tmp/x.png", "/tmp/y.zip"),
            // The computer expands ~ itself.
            """~/.local/bin/alma send file ~/Downloads/r.pdf""" to listOf("~/Downloads/r.pdf"),
            """alma send file relative.pdf""" to emptyList(),
            """echo alma send file /tmp/a.pdf""" to emptyList(),
            """alma send text hello""" to emptyList(),
            """alma send file --chat c1 /tmp/a.pdf""" to listOf("/tmp/a.pdf"),
            // Further cases of the same reading.
            """cd /x && alma send file "/Users/me/out/报告 (v2).pdf" "the report"""" to listOf("/Users/me/out/报告 (v2).pdf"),
            """alma send file /tmp/a.pdf; /opt/bin/alma send video /tmp//b/../c.mp4""" to listOf("/tmp/a.pdf", "/tmp/c.mp4"),
            "alma send image /tmp/a\\ b.png\nalma send doc --text 'hi there' /tmp/d.docx" to listOf("/tmp/a b.png", "/tmp/d.docx"),
            """alma send file "/tmp/q\"uote.pdf"""" to listOf("/tmp/q\"uote.pdf"),
            """git log | alma send file /tmp/log.txt""" to listOf("/tmp/log.txt"),
            """xalma send file /tmp/a.pdf""" to emptyList(),
            """alma send file""" to emptyList(),
        )) {
            assertEquals(cmd, want, HerdrSent.files(cmd))
        }
    }

    @Test fun widget() {
        assertEquals(
            listOf(HerdrSent.Sent("/tmp/w/sales.html", true, "Q3 sales"), HerdrSent.Sent("/tmp/r.pdf")),
            HerdrSent.sends("alma send widget \"/tmp/w/sales.html\" Q3 sales && alma send file /tmp/r.pdf"),
        )
        assertEquals(listOf("/tmp/w/chart.html"), HerdrSent.files("alma send widget '/tmp/w/chart.html'"))
    }

    /** Where the command's output goes is no part of the widget's title. */
    @Test fun titleWithoutRedirections() {
        for ((cmd, title) in listOf(
            """alma send widget "/tmp/demo.html" "交互预览标题" 2>&1""" to "交互预览标题",
            """alma send widget /tmp/demo.html Q3 sales >/dev/null 2>&1""" to "Q3 sales",
            """alma send widget /tmp/demo.html Q3 sales > /tmp/out.log""" to "Q3 sales",
            """alma send widget /tmp/demo.html Q3 sales &>>/tmp/out.log && echo ok""" to "Q3 sales",
            """alma send widget /tmp/demo.html Q3 sales 2>&1 | tail -1""" to "Q3 sales",
            """alma send widget /tmp/demo.html Q3 sales &""" to "Q3 sales",
            """2>/dev/null alma send widget /tmp/demo.html Top 10 </dev/null""" to "Top 10",
            """alma send widget /tmp/demo.html "A > B & C < D" "2">&1""" to "A > B & C < D 2",
        )) {
            assertEquals(cmd, listOf(HerdrSent.Sent("/tmp/demo.html", true, title)), HerdrSent.sends(cmd))
        }
    }

    @Test fun shellWords() {
        assertEquals(listOf("a", "&&", "b c", "|", "d", ";", "e", "||", "f", "&", "g"), HerdrSent.shellWords("""a&&"b c"|d;e || f & g"""))
        assertEquals(listOf("one", "two"), HerdrSent.shellWords("one \\\ntwo"))
        assertEquals(listOf("""a\b""", "c\$d"), HerdrSent.shellWords("""'a\b' "c\${'$'}d""""))
    }

    private fun tool(cmd: String, done: Boolean = true, isError: Boolean = false, name: String = "Bash") =
        HerdrToolCall("t", name, null, mapOf("command" to JsonValue.Str(cmd)), null, emptyList(), isError, done)

    @Test fun onlyFinishedSuccessfulShellCalls() {
        assertEquals(listOf("/tmp/a.pdf"), HerdrSent.files(tool("alma send file /tmp/a.pdf")))
        assertEquals(emptyList<String>(), HerdrSent.files(tool("alma send file /tmp/a.pdf", done = false)))
        assertEquals(emptyList<String>(), HerdrSent.files(tool("alma send file /tmp/a.pdf", isError = true)))
        assertEquals(emptyList<String>(), HerdrSent.files(tool("alma send file /tmp/a.pdf", name = "exec_command")))
    }

    private fun ran(cmd: String, result: String, name: String = "Bash", done: Boolean = true, isError: Boolean = false) =
        HerdrSent.sends(HerdrToolCall("t", name, null, mapOf("command" to JsonValue.Str(cmd)), result, emptyList(), isError, done))

    /** The line `alma send` prints says what was sent, whatever the command
     *  line looks like: a PDF sent with `"$A" send file` had no card, and was
     *  not under Artifacts. */
    @Test fun whatTheSendPrinted() {
        val file = " to the user: it shows in their Alma chat as a file they can open."
        val widget = " to the user: their Alma chat draws it as a live widget."
        val pdf = "/Users/me/out/赞助方案（12 月版）.pdf"
        val sent = listOf(HerdrSent.Sent(pdf))
        val none = emptyList<HerdrSent.Sent>()
        assertEquals(sent, ran("A=\$(command -v alma || echo ~/.local/bin/alma); \"\$A\" send file \"$pdf\" \"方案\"; echo \"exit \$?\"", "✅ Sent $pdf$file\nexit 0"))
        assertEquals(sent, ran("bash deliver.sh", "made it\r\n✅ Sent $pdf$file\r\n"))
        assertEquals(sent, ran("bash deliver.sh", "✅ Sent $pdf$file", name = "exec"))
        // Sent, then a later step failed.
        assertEquals(sent, ran("alma send file \"\$F\" && false", "✅ Sent $pdf$file", isError = true))
        assertEquals(none, ran("bash deliver.sh", "✅ Sent $pdf$file", done = false))
        // Not a line of its own, not a path, not sent.
        assertEquals(none, ran("grep -rn Sent .", "a.txt:3:✅ Sent $pdf$file"))
        assertEquals(none, ran("bash deliver.sh", "✅ Sent r.pdf$file"))
        assertEquals(none, ran("bash deliver.sh", "✅ Sent text to their Alma chat"))
        assertEquals(listOf(HerdrSent.Sent("C:\\Users\\me\\r.pdf")), ran("bash deliver.sh", "✅ Sent C:\\Users\\me\\r.pdf$file"))
        // An older CLI's words leave it to the command line.
        assertEquals(listOf(HerdrSent.Sent("/tmp/r.pdf")), ran("alma send file /tmp/r.pdf", "✅ Sent r.pdf$file"))
        // A widget has its title from the command, and is drawn only when
        // the command sent one.
        val page = "✅ Sent /tmp/w.html$widget"
        assertEquals(listOf(HerdrSent.Sent("/tmp/w.html", true, "Q3 sales")), ran("alma send widget /tmp/w.html Q3 sales", page))
        assertEquals(listOf(HerdrSent.Sent("/tmp/w.html", true)), ran("\"\$A\" send widget \"\$W\"", page))
        assertEquals(listOf(HerdrSent.Sent("/tmp/w.html")), ran("cat notes.txt", page))
    }

    /** What the agent said the file is: printed on the line after the send's,
     *  or, by an older CLI, only on the command line. As TestHdcSentCaption
     *  on the desktop. */
    @Test fun caption() {
        val sent = "✅ Sent /tmp/r.pdf to the user: it shows in their Alma chat as a file they can open."
        for ((name, cmd, out, want) in listOf(
            listOf("printed", "alma send file \"\$F\" \"\$NOTE\"", "$sent\nCaption: 第三季度销售，按地区分\n", "第三季度销售，按地区分"),
            listOf("printed, CRLF", "alma send file \"\$F\"", "$sent\r\nCaption: Q3 sales\r\ndone\r\n", "Q3 sales"),
            listOf("printed wins", "alma send file /tmp/r.pdf \"a   b\"", "$sent\nCaption: a b", "a b"),
            listOf("not right after", "alma send file \"\$F\"", "$sent\n\nCaption: another tool's", ""),
            listOf("older CLI", "alma send file /tmp/r.pdf Q3 sales 2>&1", "$sent\n", "Q3 sales"),
            listOf("older CLI, a variable", "alma send file /tmp/r.pdf \"\$NOTE\"", "$sent\n", ""),
            listOf("older CLI, a price", "alma send file /tmp/r.pdf 'Costs \$5 a month'", "$sent\n", "Costs \$5 a month"),
            listOf("command, flag first", "alma send file --caption \"Q3 sales\" /tmp/r.pdf", "", "Q3 sales"),
            listOf("command, flag last", "alma send photo /tmp/r.pdf --caption \"Q3 sales\" && ls", "", "Q3 sales"),
            listOf("command, other flags", "alma send file /tmp/r.pdf --thread t1 Q3 sales --id x", "", "Q3 sales"),
            listOf("none", "alma send file /tmp/r.pdf", "", ""),
        )) {
            assertEquals(name, listOf(HerdrSent.Sent("/tmp/r.pdf", caption = want)), ran(cmd, out))
        }
        // One file sent twice by one command: each send keeps its own, and
        // the chat, which shows the file once, the later.
        val twice = ran("alma send file /tmp/r.pdf first; alma send file /tmp/r.pdf second", "$sent\n$sent\n")
        assertEquals(listOf("first", "second"), twice.map { it.caption })
        assertEquals(
            listOf(HerdrSent.Sent("/tmp/r.pdf", caption = "second"), HerdrSent.Sent("/tmp/b.png")),
            HerdrSent.once(twice + HerdrSent.Sent("/tmp/r.pdf") + HerdrSent.Sent("/tmp/b.png")),
        )
        // A widget's is its title.
        assertEquals(
            listOf(HerdrSent.Sent("/tmp/w.html", true, "Q3 sales")),
            ran("\"\$A\" send widget \"\$W\" \"\$T\"", "✅ Sent /tmp/w.html to the user: their Alma chat draws it as a live widget.\nCaption: Q3 sales"),
        )
    }

    @Test fun routeAndCard() {
        assertEquals("/api/herdr/sent?pane=p%201&path=/Users/me/a%20b.pdf", HerdrSent.url("p 1", "/Users/me/a b.pdf"))
        assertEquals("/api/herdr/sent?pane=p1&path=~/Downloads/r.pdf", HerdrSent.url("p1", "~/Downloads/r.pdf"))
        assertEquals("报告 (v2).pdf", HerdrSent.name("/Users/me/out/报告 (v2).pdf"))
        assertEquals("r.pdf", HerdrSent.name("""C:\Users\me\r.pdf"""))
        val videoRoute = HerdrSent.url("hc:t1kc", "/tmp/breeze_ref/promo_A.mp4")
        assertEquals(true, ChatFileParts.isVideo(HerdrSent.name("/tmp/breeze_ref/promo_A.mp4"), null))
        assertEquals(videoRoute, AlmaApi.backendImagePath(videoRoute))
        assertEquals(true, HerdrSent.isImage("/tmp/x.PNG"))
        assertEquals(false, HerdrSent.isImage("/tmp/x.pdf"))
        assertEquals("Update Alma on your computer to do this from here.", HerdrSent.failure(404, "Route not found"))
        assertEquals("No longer on the computer", HerdrSent.failure(404, null))
        assertEquals("Too large to open here", HerdrSent.failure(413, null))
        val t = L10n.Table().apply {
            for (f in listOf("zh-Hans.strings", "zh-Hans.android.strings")) load(File("src/main/assets/l10n/$f").readText())
        }
        for (s in listOf(404 to null, 404 to "Route not found", 413 to null, 500 to null).map { HerdrSent.failure(it.first, it.second) }) {
            assertNotNull("untranslated: $s", t.lookup(s))
        }
    }
}
