package me.yetone.alma.artifacts

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.networking.Idempotency
import me.yetone.alma.relay.RelayError
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.nio.ByteBuffer
import java.nio.ByteOrder
import kotlin.math.PI
import kotlin.math.sin

/** Voice input through the computer's speech service (iOS ComputerASRTests). */
class ComputerASRTest {
    private class Call(val method: String, val path: String, val headers: Map<String, String>, val body: ByteArray)

    /** Answers in turn; a null answer is a link that dropped. */
    private class Computer(vararg answers: Pair<Int, String>?) : Backend {
        private val left = ArrayDeque(answers.toList())
        val calls = mutableListOf<Call>()
        override val displayName = "fake"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            calls += Call(method, path, headers, body ?: ByteArray(0))
            val (status, json) = left.removeFirst() ?: throw RelayError.NotConnected()
            return HttpResponse(status, emptyMap(), json.toByteArray())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
            throw RelayError.NotConnected()
        override suspend fun socket(path: String): BackendSocket = throw RelayError.NotConnected()
        override suspend fun shutdown() {}
    }

    private fun tone(seconds: Double, loudness: Double = 8000.0): ByteArray {
        val n = (seconds * 16_000).toInt()
        val out = ByteBuffer.allocate(n * 2).order(ByteOrder.LITTLE_ENDIAN)
        for (i in 0 until n) out.putShort((loudness * sin(2 * PI * 440 * i / 16_000)).toInt().toShort())
        return out.array()
    }

    private fun said(work: suspend () -> Unit): String? = runBlocking {
        try {
            work()
            null
        } catch (e: ComputerSpeech.Failure) {
            e.message
        }
    }

    @Test fun theRecordingGoesAsAWavFile() = runBlocking {
        val mac = Computer(200 to """{"text":" 今天先到这里。 ","language":"zh"}""")
        val pcm = tone(1.0)
        assertEquals("今天先到这里。", ComputerSpeech.words(pcm, mac))
        val call = mac.calls.single()
        assertEquals("POST", call.method)
        assertEquals("/api/speech/transcribe", call.path)
        assertEquals("audio/wav", call.headers["content-type"])
        assertTrue(call.headers[Idempotency.HEADER].orEmpty().isNotEmpty())
        assertEquals(44 + 32_000, call.body.size)
        assertEquals("RIFF", String(call.body, 0, 4))
        assertEquals("WAVEfmt ", String(call.body, 8, 8))
        assertEquals("data", String(call.body, 36, 4))
        val head = ByteBuffer.wrap(call.body).order(ByteOrder.LITTLE_ENDIAN)
        assertEquals(36 + 32_000, head.getInt(4))
        assertEquals(16, head.getInt(16))
        assertEquals("PCM", 1, head.getShort(20).toInt())
        assertEquals("mono", 1, head.getShort(22).toInt())
        assertEquals(16_000, head.getInt(24))
        assertEquals(32_000, head.getInt(28))
        assertEquals(2, head.getShort(32).toInt())
        assertEquals(16, head.getShort(34).toInt())
        assertEquals(32_000, head.getInt(40))
        assertArrayEquals(pcm, call.body.copyOfRange(44, call.body.size))
    }

    @Test fun aLostAnswerIsAskedForAgain() = runBlocking {
        val mac = Computer(null, 200 to """{"text":"Open the file."}""")
        assertEquals("Open the file.", ComputerSpeech.words(tone(1.0), mac))
        assertEquals(2, mac.calls.size)
        assertEquals("the same request, not a second one", mac.calls[0].headers, mac.calls[1].headers)
    }

    @Test fun whatTheComputerRefusesIsSaid() {
        for ((answer, message) in listOf(
            (502 to """{"error":"Invalid API key"}""") to "Invalid API key",
            (400 to """{"error":"No speech provider is set up"}""") to
                "Choose a speech service in Alma on your computer: Settings → Voice → Speech input.",
            (404 to "Not found") to "Update Alma on your computer to use its speech service.",
            (500 to "") to "HTTP 500",
        )) {
            val mac = Computer(answer)
            assertEquals(message, said { ComputerSpeech.words(tone(1.0), mac) })
            assertEquals("asked once: $message", 1, mac.calls.size)
        }
    }

    @Test fun aLongRecordingIsCutWhereItIsQuiet() {
        val second = ComputerSpeech.bytesPerSecond
        val talk = tone(17.0) + ByteArray(second) + tone(12.0)
        val parts = ComputerSpeech.parts(talk, 20 * second)
        assertEquals(2, parts.size)
        assertTrue("cut in the quiet second", parts[0].size in 17 * second..18 * second)
        assertArrayEquals(talk, parts[0] + parts[1])

        val steady = tone(45.0)
        val cut = ComputerSpeech.parts(steady, 20 * second)
        assertEquals(3, cut.size)
        assertTrue("whole samples, none too long", cut.all { it.size % 2 == 0 && it.size <= 20 * second })
        assertArrayEquals(steady, cut.reduce { a, b -> a + b })
        assertEquals(1, ComputerSpeech.parts(tone(1.0)).size)
    }

    @Test fun partsAreJoinedAsTheScriptIsWritten() {
        assertEquals("今天先到这里。明天继续", ComputerSpeech.joined(listOf("今天先到这里。", "明天继续")))
        assertEquals("Open the file. Then run it", ComputerSpeech.joined(listOf("Open the file.", "Then run it")))
        assertEquals("打开 main.go", ComputerSpeech.joined(listOf("打开", "main.go")))
        assertEquals("오늘은 여기까지 내일 계속", ComputerSpeech.joined(listOf("오늘은 여기까지", "내일 계속")))
        assertEquals("", ComputerSpeech.joined(listOf("", "")))
    }

    @Test fun thePipeSendsWhatItHeardOnce() = runBlocking {
        val heard = mutableListOf<Int>()
        val pipe = ComputerPipe { heard += it.size; "好的" }
        assertEquals(60_000L, pipe.settleMs)
        repeat(40) { pipe.take(tone(1.0)) }
        assertEquals("longer with the recording", 80_000L, pipe.settleMs)
        assertEquals("好的", pipe.finish())
        pipe.take(tone(1.0))
        assertEquals("No words were heard. Try again.", said { pipe.finish() })
        assertEquals(listOf(40 * ComputerSpeech.bytesPerSecond), heard)
    }

    @Test fun nothingHeardIsSaid() {
        var asked = 0
        val slip = ComputerPipe { asked++; "x" }
        slip.take(tone(0.1))
        assertEquals("No words were heard. Try again.", said { slip.finish() })
        assertEquals("a slip of the finger is not sent", 0, asked)
        val quiet = ComputerPipe { asked++; "" }
        quiet.take(tone(1.0))
        assertEquals("No words were heard. Try again.", said { quiet.finish() })
        assertEquals(1, asked)
    }

    @Test fun stopEndsTheRequest() = runBlocking {
        val began = CompletableDeferred<Unit>()
        val ended = CompletableDeferred<Unit>()
        val pipe = ComputerPipe {
            began.complete(Unit)
            try {
                awaitCancellation()
            } finally {
                ended.complete(Unit)
            }
        }
        pipe.take(tone(1.0))
        val waiting = launch {
            pipe.finish()
            fail("no words after stop")
        }
        withTimeout(5_000) {
            began.await()
            pipe.stop()
            ended.await()
            waiting.join()
        }
    }

    @Test fun theServiceChosenOnTheComputer() {
        fun service(json: String) = ComputerSpeech.service(JsonValue.parse(json))
        assertEquals("Xiaomi MiMo", service("""{"whisper":{"provider":"mimo"}}"""))
        assertEquals("Deepgram", service("""{"whisper":{"provider":"deepgram"}}"""))
        assertNull("on-device Whisper is not for the phone", service("""{"whisper":{"provider":"local"}}"""))
        assertNull(service("""{"whisper":{}}"""))
        assertNull(ComputerSpeech.service(null))
    }
}
