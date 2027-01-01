// Voice input through the computer's speech service: the phone records, the
// computer sends the recording to the service chosen in its settings and
// answers with the words. Its keys never leave the computer. The Android
// twin of ComputerASR.swift; keep in sync.

package me.yetone.alma.artifacts

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.withContext
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.networking.Idempotency
import me.yetone.alma.support.JsonValue
import java.io.ByteArrayOutputStream
import java.util.concurrent.locks.ReentrantLock
import kotlin.concurrent.withLock

object ComputerSpeech {
    /** 16 kHz, 16-bit, mono. */
    const val bytesPerSecond = 32_000
    /** Five minutes a request: 9.6 MB, well under what the computer takes. */
    const val partBytes = 300 * bytesPerSecond
    /** Shorter than this is a slip of the finger, not speech. */
    const val minimumBytes = bytesPerSecond / 5

    /** What to tell the reader. */
    class Failure(message: String) : Exception(message)

    /** The words in a recording (16 kHz 16-bit mono), in the language set
     *  on the computer. */
    suspend fun words(pcm: ByteArray, backend: Backend): String =
        joined(parts(pcm).map { transcribe(wav(it), backend) }.filter { it.isNotEmpty() })

    private suspend fun transcribe(wav: ByteArray, backend: Backend): String {
        // One key for both tries: the computer runs a keyed request once and
        // answers the second with the first's words, so a link that drops
        // under the answer costs no second transcription.
        val headers = mapOf("content-type" to "audio/wav", Idempotency.HEADER to Idempotency.newKey())
        val r = try {
            backend.request("POST", "/api/speech/transcribe", headers, wav)
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            backend.request("POST", "/api/speech/transcribe", headers, wav)
        }
        val text = if (r.isOK) r.json?.get("text")?.string else null
        return (text ?: throw failure(r)).trim()
    }

    /** What went wrong, in the reader's words where the phone knows them,
     *  else as the provider said it. */
    fun failure(r: HttpResponse): Failure {
        val said = r.json?.get("error")?.string
        return Failure(
            when {
                said == "No speech provider is set up" ->
                    "Choose a speech service in Alma on your computer: Settings → Voice → Speech input."
                r.status == 404 && said == null -> "Update Alma on your computer to use its speech service."
                else -> said ?: "HTTP ${r.status}"
            },
        )
    }

    /** Cut in parts of at most [limit], each at the quietest tenth of a
     *  second near its end, so that no word is split. */
    fun parts(pcm: ByteArray, limit: Int = partBytes): List<ByteArray> {
        val out = mutableListOf<ByteArray>()
        val window = bytesPerSecond / 10
        var start = 0
        while (pcm.size - start > limit) {
            val end = start + limit
            var best = end
            var quietest = Double.POSITIVE_INFINITY
            var at = maxOf(start + window, end - 10 * bytesPerSecond)
            while (at + window <= end) {
                val loudness = energy(pcm, at, window)
                if (loudness <= quietest) {
                    quietest = loudness
                    best = at + window / 2
                }
                at += window
            }
            best -= (best - start) % 2
            out += pcm.copyOfRange(start, best)
            start = best
        }
        out += pcm.copyOfRange(start, pcm.size)
        return out
    }

    private fun energy(pcm: ByteArray, at: Int, count: Int): Double {
        var sum = 0.0
        var i = at
        while (i + 1 < at + count) {
            val sample = ((pcm[i + 1].toInt() shl 8) or (pcm[i].toInt() and 0xFF)).toDouble()
            sum += sample * sample
            i += 2
        }
        return sum
    }

    /** Parts put together: a space between words, none between two
     *  characters of a script written without them. */
    fun joined(parts: List<String>): String {
        val out = StringBuilder()
        for (next in parts) {
            if (next.isEmpty()) continue
            if (out.isNotEmpty() && !(unspaced(out.codePointBefore(out.length)) && unspaced(next.codePointAt(0)))) out.append(' ')
            out.append(next)
        }
        return out.toString()
    }

    /** Kana, Han and their punctuation, full-width forms. Not Hangul:
     *  Korean is written with spaces. */
    private fun unspaced(c: Int): Boolean =
        c in 0x3000..0x30FF || c in 0x3400..0x9FFF || c in 0xF900..0xFAFF || c in 0xFF00..0xFFEF || c in 0x20000..0x3FFFF

    /** A WAV file around 16 kHz 16-bit mono samples. */
    fun wav(pcm: ByteArray): ByteArray {
        val out = ByteArrayOutputStream(pcm.size + 44)
        fun le(v: Int, bytes: Int) = repeat(bytes) { out.write(v shr (8 * it)) }
        out.write("RIFF".toByteArray()); le(36 + pcm.size, 4)
        out.write("WAVEfmt ".toByteArray()); le(16, 4)
        le(1, 2); le(1, 2); le(16_000, 4); le(bytesPerSecond, 4); le(2, 2); le(16, 2)
        out.write("data".toByteArray()); le(pcm.size, 4)
        out.write(pcm)
        return out.toByteArray()
    }

    /** The service chosen on the computer, by name; null when there is none
     *  it can use for the phone (on-device Whisper included). */
    fun service(settings: JsonValue?): String? = when (settings?.get("whisper")?.get("provider")?.string) {
        "deepgram" -> "Deepgram"
        "soniox" -> "Soniox"
        "assemblyai" -> "AssemblyAI"
        "gladia" -> "Gladia"
        "dashscope" -> "Qwen (DashScope)"
        "doubao" -> "Doubao (Volcengine)"
        "mimo" -> "Xiaomi MiMo"
        "openai-compatible" -> "OpenAI compatible"
        else -> null
    }
}

class ComputerPipe(private val transcribe: suspend (ByteArray) -> String) : DictationPipe {
    constructor(backend: Backend) : this({ ComputerSpeech.words(it, backend) })

    private val mic = MicTap()
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val lock = ReentrantLock()
    // Under `lock`.
    private var audio = ByteArrayOutputStream()
    private var closed = false
    private var asking: Deferred<String>? = null

    /** The upload and the provider's work, both longer with the recording. */
    override val settleMs: Long
        get() = 60_000 + lock.withLock { audio.size() }.toLong() * 1000 / (2 * ComputerSpeech.bytesPerSecond)

    override suspend fun start(onText: (String) -> Unit, onLevel: (Double) -> Unit, onError: (String) -> Unit) {
        mic.start(onLevel) { buf, n -> take(bytes(buf, n)) }
        // Let go while the microphone was opening: stop() found nothing to stop.
        if (lock.withLock { closed }) mic.stop()
    }

    private fun bytes(buf: ShortArray, n: Int): ByteArray {
        val out = ByteArray(n * 2)
        for (i in 0 until n) {
            val v = buf[i].toInt()
            out[2 * i] = v.toByte()
            out[2 * i + 1] = (v shr 8).toByte()
        }
        return out
    }

    fun take(samples: ByteArray) {
        lock.withLock { if (!closed) audio.write(samples, 0, samples.size) }
    }

    override suspend fun finish(): String {
        // Stopping joins the recording thread: not on the main one.
        withContext(Dispatchers.IO) { mic.stop() }
        val job = lock.withLock {
            if (closed) return@withLock null
            closed = true
            val recorded = audio.toByteArray()
            audio = ByteArrayOutputStream()
            if (recorded.size < ComputerSpeech.minimumBytes) return@withLock null
            scope.async { transcribe(recorded) }.also { asking = it }
        }
        val words = job?.await().orEmpty()
        if (words.isEmpty()) throw ComputerSpeech.Failure("No words were heard. Try again.")
        return words
    }

    override fun stop() {
        mic.stop()
        lock.withLock {
            closed = true
            audio = ByteArrayOutputStream()
            asking?.cancel()
            asking = null
        }
    }
}
