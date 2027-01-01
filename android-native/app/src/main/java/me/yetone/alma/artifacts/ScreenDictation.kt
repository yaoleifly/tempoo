// Speak, and the words are typed on the Mac. Typing is the slow part of
// driving a desktop from a phone, so the keyboard bar and the full-screen
// page both carry a microphone: tap it, talk, watch the words appear in
// the pill, tap send (or the microphone again) and they land in whatever
// has focus on the Mac, through the same `text` input a typed message
// uses. The agent chat's composer takes the words the same way.
//
// The engines, picked in Settings → Voice Input (DictationEngine): the
// system's (android.speech.SpeechRecognizer), in the phone's own language,
// on the device when the language allows (iOS: Apple's); SenseVoice,
// streaming Paraformer and FireRedASR, run locally by sherpa-onnx once
// their models are downloaded (LocalASR.kt); and Doubao, Volcengine's
// streaming recognizer, with the reader's own keys (DoubaoASR.kt).

package me.yetone.alma.artifacts

import android.Manifest
import android.annotation.SuppressLint
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Bundle
import android.speech.RecognitionListener
import android.speech.RecognizerIntent
import android.speech.SpeechRecognizer
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.core.animateDpAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableDoubleStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.invisibleToUser
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.core.content.ContextCompat
import java.util.Locale
import kotlin.math.abs
import kotlin.math.max
import kotlin.math.min
import kotlin.math.sin
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.MainScope
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.Motion
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.bold
import me.yetone.alma.design.pressable
import me.yetone.alma.design.semibold
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.Log
import me.yetone.alma.support.Platform
import me.yetone.alma.settings.DictationEngine
import me.yetone.alma.support.sharedStateListOf

class Dictation {
    sealed class State {
        data object Idle : State()
        data object Starting : State()
        data object Listening : State()
        /** Stopped listening; the engine is settling the last words. */
        data object Finishing : State()
        data class Failed(val message: String) : State()
    }

    var state: State by mutableStateOf(State.Idle)
        private set
    /** The words so far, revised as recognition catches up. */
    var transcript by mutableStateOf("")
        private set
    /** Loudness of the last stretch of audio, 0…1, for the meter. */
    var level by mutableDoubleStateOf(0.0)
        private set

    /** The engine gives its words only once listening stops, so none while
     *  talking is no sign of nothing heard. */
    var wordsAfter by mutableStateOf(false)
        private set
    /** The paired computer, for the engine that uses its speech service.
     *  Tests put their own here. */
    internal var computer: () -> me.yetone.alma.networking.Backend? = { me.yetone.alma.app.AlmaApplication.app.api?.backend }

    val isActive: Boolean get() = state == State.Starting || state == State.Listening || state == State.Finishing

    companion object {
        /** Snapshot state: the Christmas music makes way for it. */
        private val live = sharedStateListOf<Dictation>()
        /** Some dictation has the microphone open: nothing reads aloud now. */
        val anyActive: Boolean get() = live.any { it.isActive }
        /** How long the engine may take to start listening before it's a failure. */
        const val START_TIMEOUT_MS = 12_000L
        /** What a pipe reports when the phone's recognizer can't go on. */
        const val RECOGNIZER_FAILED = "Speech recognition isn't available right now."
        /** The phone's speech service refused the microphone while Alma
         *  holds it: the service's own permission (or its maker's lock on
         *  other apps calling it, on some phones sold in China), nothing in
         *  Alma's settings. It used to say "allow Alma in Settings", and
         *  Alma was already allowed (Discord: ivan_lu). */
        const val RECOGNIZER_DENIED = "The phone's speech service can't use the microphone."
        /** The phone's recognizer failed Alma's engine once (a service that
         *  is there but doesn't work, as on some phones sold in China):
         *  until the app restarts, Alma's engine is SenseVoice alone. */
        @Volatile private var recognizerFailed = false
        /** How long to wait for the last words to settle after letting go;
         *  past it, the words shown are the words sent. */
        const val SETTLE_TIMEOUT_MS = 3_000L

        fun authorized(): Boolean =
            ContextCompat.checkSelfPermission(Platform.context, Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED

        /** Get the chosen engine ready before the first hold, so it opens
         *  at once: a local model loaded. Only for a reader who has already
         *  allowed the microphone, and never a model nobody asked for. The
         *  phone's recognizer has nothing to warm, and Alma's SenseVoice is
         *  loaded per dictation and let go after it. */
        fun prewarm() {
            if (!authorized()) return
            val engine = DictationEngine.current
            if (engine !in setOf(DictationEngine.SenseVoice, DictationEngine.FireRed, DictationEngine.Streaming)) return
            if (engine.models.isEmpty() || !engine.models.all { it.isInstalled }) return
            Thread({
                runCatching {
                    when (engine) {
                        DictationEngine.SenseVoice -> OfflineASR.senseVoice()
                        DictationEngine.FireRed -> { OfflineASR.fireRed(); Punctuator.shared() }
                        DictationEngine.Streaming -> { StreamingASR.shared(); Punctuator.shared() }
                        else -> {}
                    }
                }
            }, "alma-dictation-prewarm").apply { priority = Thread.MIN_PRIORITY }.start()
        }
    }

    private var pipe: DictationPipe? = null
    private var sample: Job? = null
    /** Recording the audio as well as hearing the words (chat hold-to-talk). */
    private var recorder: me.yetone.alma.chat.VoiceRecorder? = null
    /** The audio of the last [finish], when it was started with `record`. */
    var lastRecording: me.yetone.alma.chat.VoiceRecording? = null
        private set
    private val main = MainScope()

    // MARK: Lifecycle

    /** Start listening. The microphone permission is asked for by the
     *  button that calls this (see `rememberDictationStarter`); without it
     *  this fails with the Settings hint. Must run on the main thread. */
    fun start(record: Boolean = false) {
        if (isActive) return
        stopSample()
        transcript = ""
        level = 0.0
        lastRecording?.file?.delete()
        lastRecording = null
        // Talking over a voice message, or over Alma reading, helps no one.
        me.yetone.alma.chat.VoicePlayback.stop()
        me.yetone.alma.chat.VoiceOut.stop()
        if (this !in live) live.add(this)
        state = State.Starting
        val engine = DictationEngine.current
        // Said before the microphone is asked about: there is nothing to
        // record for without the computer.
        val paired = if (engine == DictationEngine.Computer) computer() else null
        if (engine == DictationEngine.Computer && paired == null) {
            state = State.Failed("Not connected to your computer.")
            return
        }
        if (!authorized()) {
            state = State.Failed(
                if (engine.usesSystem) "Allow Alma to use the microphone and speech recognition in Settings."
                else "Allow Alma to use the microphone in Settings."
            )
            return
        }
        // Alma's engine goes on the phone's words alone until its model is here.
        if (engine != DictationEngine.Alma) engine.models.firstOrNull { !it.isInstalled }?.let { missing ->
            state = State.Failed("Download the ${missing.title} model in Settings → Voice Input.")
            return
        }
        val pipe: DictationPipe = when (engine) {
            DictationEngine.SenseVoice -> OfflinePipe.senseVoice()
            DictationEngine.Streaming -> StreamingPipe()
            DictationEngine.FireRed -> OfflinePipe.fireRed()
            DictationEngine.Doubao -> {
                val keys = DoubaoKeys.load() ?: run {
                    state = State.Failed("Add your Doubao keys in Settings → Voice Input.")
                    return
                }
                DoubaoPipe(keys)
            }
            DictationEngine.Computer -> ComputerPipe(paired!!)
            DictationEngine.System, DictationEngine.Alma -> if (
                !SpeechRecognizer.isRecognitionAvailable(Platform.context) ||
                (engine == DictationEngine.Alma && recognizerFailed && ASRModel.senseVoice.isInstalled)
            ) {
                // A phone with no recognizer service (many sold in China
                // ship none): Alma's engine is SenseVoice alone, its words
                // read again every 600 ms as the reader talks.
                if (engine == DictationEngine.Alma && ASRModel.senseVoice.isInstalled) {
                    Log.app.info("dictation: no system recognizer; Alma's engine uses SenseVoice alone")
                    OfflinePipe.senseVoice()
                } else {
                    state = State.Failed(
                        if (engine == DictationEngine.Alma) {
                            ASRDownloads.start(ASRModel.senseVoice)
                            "No speech recognizer on this phone. SenseVoice is downloading for Alma's engine."
                        } else {
                            "No speech recognizer on this phone. Pick Alma in Settings → Voice Input."
                        }
                    )
                    return
                }
            } else {
                if (engine == DictationEngine.Alma && android.os.Build.VERSION.SDK_INT >= 33 && AlmaEngine.canRescore) {
                    AlmaPipe(Rescorer.senseVoice())
                } else {
                    // The Alma engine before its model is here: the phone's
                    // words alone, and the model fetched on Wi-Fi meanwhile.
                    if (engine == DictationEngine.Alma && !ASRModel.senseVoice.isInstalled && AlmaEngine.couldRescore) {
                        ASRDownloads.start(ASRModel.senseVoice, quietly = true)
                    }
                    AudioPipe()
                }
            }
        }
        this.pipe = pipe
        wordsAfter = pipe.settleMs != null
        // The system recognizer listens in its own process, so its audio
        // never reaches the app: with it a hold-to-talk sends words only.
        if (record && pipe !is AudioPipe) {
            me.yetone.alma.chat.VoiceRecorder.create()?.let { r ->
                recorder = r
                MicTap.tee = r::write
            }
        }
        // Pipes report from their own threads; the state is the UI's.
        val onMain = android.os.Handler(android.os.Looper.getMainLooper())
        // An engine that never starts (a busy recognizer service, a stuck
        // microphone) fails instead of leaving the pill spinning.
        main.launch {
            kotlinx.coroutines.delay(START_TIMEOUT_MS)
            if (this@Dictation.pipe === pipe && state == State.Starting) {
                this@Dictation.pipe = null
                dropRecording()
                pipe.stop()
                Log.app.error("dictation: no start in ${START_TIMEOUT_MS / 1000}s (${engine.name})")
                state = State.Failed("Dictation didn't start. Try again.")
            }
        }
        main.launch {
            try {
                pipe.start(
                    onText = { text -> onMain.post { if (this@Dictation.pipe === pipe) transcript = text } },
                    onLevel = { l ->
                        onMain.post {
                            if (this@Dictation.pipe === pipe) {
                                level = l
                                // The meter goes live with the first audio,
                                // not when the engine says it is ready.
                                if (state == State.Starting) state = State.Listening
                            }
                        }
                    },
                    onError = { message ->
                        onMain.post {
                            if (this@Dictation.pipe === pipe && this@Dictation.isActive) {
                                this@Dictation.pipe = null
                                dropRecording()
                                pipe.stop()
                                // Alma's engine on a recognizer that fails
                                // before any words: start again on SenseVoice.
                                val broken = message == RECOGNIZER_FAILED || message == RECOGNIZER_DENIED
                                if (broken && engine == DictationEngine.Alma && pipe is AudioPipe &&
                                    transcript.isEmpty() && ASRModel.senseVoice.isInstalled && !recognizerFailed
                                ) {
                                    Log.app.error("dictation: the phone's recognizer failed ($message); Alma's engine uses SenseVoice alone from now on")
                                    recognizerFailed = true
                                    state = State.Idle
                                    start(record)
                                } else if (message == RECOGNIZER_DENIED) {
                                    // Alma's own model hears without the phone's service.
                                    state = State.Failed(
                                        if (engine == DictationEngine.Alma) {
                                            recognizerFailed = true
                                            ASRDownloads.start(ASRModel.senseVoice)
                                            "$RECOGNIZER_DENIED SenseVoice is downloading for Alma's engine."
                                        } else {
                                            "$RECOGNIZER_DENIED Pick Alma in Settings → Voice Input."
                                        }
                                    )
                                } else {
                                    state = State.Failed(message)
                                }
                            }
                        }
                    },
                )
            } catch (e: Throwable) {
                pipe.stop()
                if (this@Dictation.pipe === pipe) {
                    this@Dictation.pipe = null
                    dropRecording()
                    state = State.Failed(e.message ?: "No microphone input.")
                }
                return@launch
            }
            // start() may have been cancelled meanwhile.
            if (this@Dictation.pipe === pipe && state == State.Starting) state = State.Listening
        }
    }

    /** Stop listening and hand back what was heard, once the engine has
     *  settled the last words. Empty if dictation was cancelled meanwhile. */
    suspend fun finish(): String {
        val pipe = this.pipe
        // The recording ends at the release, not when the words settle.
        val rec = recorder
        recorder = null
        if (rec != null) {
            MicTap.tee = null
            lastRecording = kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) { rec.finish() }
        }
        if (state == State.Listening && pipe != null) {
            state = State.Finishing
            var failure: String? = null
            val settled = kotlinx.coroutines.withTimeoutOrNull(pipe.settleMs ?: SETTLE_TIMEOUT_MS) {
                try {
                    Settled(pipe.finish())
                } catch (e: kotlinx.coroutines.CancellationException) {
                    throw e
                } catch (e: Throwable) {
                    failure = e.message ?: "The connection may be slow. Try again."
                    Settled(null)
                }
            }
            if (this.pipe !== pipe || state != State.Finishing) return ""
            // An engine slow to settle keeps the words already shown; one
            // whose words come only at the end has none to keep.
            if (settled == null && wordsAfter) failure = "The words took too long to come. Try again."
            failure?.let { message ->
                Log.app.error("dictation: no words from the engine")
                lastRecording?.file?.delete()
                lastRecording = null
                cancel()
                state = State.Failed(message)
                return ""
            }
            settled?.words?.let { transcript = it }
        }
        val text = transcript.trim()
        cancel()
        return text
    }

    private class Settled(val words: String?)

    /** Hand over the last recording; the caller owns the file from here. */
    fun takeRecording(): me.yetone.alma.chat.VoiceRecording? = lastRecording.also { lastRecording = null }

    private fun dropRecording() {
        recorder?.let { r ->
            recorder = null
            MicTap.tee = null
            r.cancel()
        }
    }

    fun cancel() {
        stopSample()
        dropRecording()
        pipe?.stop()
        pipe = null
        state = State.Idle
        transcript = ""
        level = 0.0
        live.remove(this)
    }

    fun dismissFailure() {
        if (state is State.Failed) state = State.Idle
    }

    /** A listening pill with words arriving, for screenshot runs on an
     *  emulator that has no microphone. */
    fun startSample(text: String = "帮我把这个页面的标题改成深色模式下也能看清") {
        cancel()
        state = State.Listening
        sample = main.launch {
            var shown = 0
            var tick = 0
            val count = text.codePointCount(0, text.length)
            while (isActive) {
                if (shown < count && tick % 3 == 0) {
                    shown += 1
                    transcript = text.substring(0, text.offsetByCodePoints(0, shown))
                }
                level = 0.25 + 0.6 * abs(sin(tick * 0.7)) * (if (shown < count) 1.0 else 0.2)
                tick += 1
                delay(80)
            }
        }
    }

    private fun stopSample() {
        sample?.cancel()
        sample = null
    }

}

// MARK: - Audio → recognizer

/** The microphone feeding a recognizer. Audio and recognition callbacks
 *  may arrive off the main thread, so pipes report through plain
 *  callbacks and Dictation hops back to the main thread. */
interface DictationPipe {
    /** Called on the main thread. Throws when the engine can't start. */
    suspend fun start(onText: (String) -> Unit, onLevel: (Double) -> Unit, onError: (String) -> Unit)
    /** Stop the microphone and return the final words, for engines that
     *  settle them only after the audio ends; null keeps what was shown.
     *  `stop()` still follows. Throws, with words for the reader, when an
     *  engine whose words come only now has none. */
    suspend fun finish(): String? = null
    /** How long [finish] may take, for an engine whose words come only from
     *  it; null for one that shows them while the reader talks. */
    val settleMs: Long? get() = null
    fun stop()
}

/** Loudness for the meter, every few buffers: enough for a meter, not a flood. */
class LevelGauge {
    private var smoothed = 0.0
    private var buffers = 0

    fun take(samples: ShortArray, count: Int): Double? {
        buffers += 1
        if (buffers % 3 != 0 || count <= 0) return null
        var sum = 0.0
        for (i in 0 until count) {
            val v = samples[i] / 32768.0
            sum += v * v
        }
        val rms = kotlin.math.sqrt(sum / count)
        // Speech sits around -40…-10 dBFS; map that onto 0…1.
        val db = 20 * kotlin.math.log10(max(rms, 1e-6))
        val norm = min(1.0, max(0.0, (db + 45) / 35))
        smoothed = smoothed * 0.6 + norm * 0.4
        return smoothed
    }
}

/** The microphone as 16 kHz mono 16-bit PCM (what both sherpa-onnx and
 *  Doubao take, so no converter as on iOS), with the meter's level on the
 *  side. Buffers arrive on the tap's own thread, 1024 samples (64 ms) at
 *  a time — the iOS tap's size. */
class MicTap {
    @Volatile private var running = false
    private var record: android.media.AudioRecord? = null
    private var thread: Thread? = null
    private val gauge = LevelGauge()

    @SuppressLint("MissingPermission")
    fun start(onLevel: (Double) -> Unit, onBuffer: (ShortArray, Int) -> Unit) {
        val rate = 16000
        val min = android.media.AudioRecord.getMinBufferSize(rate, android.media.AudioFormat.CHANNEL_IN_MONO, android.media.AudioFormat.ENCODING_PCM_16BIT)
        if (min <= 0) throw IllegalStateException("No microphone input.")
        val r = android.media.AudioRecord(
            android.media.MediaRecorder.AudioSource.VOICE_RECOGNITION, rate,
            android.media.AudioFormat.CHANNEL_IN_MONO, android.media.AudioFormat.ENCODING_PCM_16BIT,
            max(min, 1024 * 2 * 4),
        )
        if (r.state != android.media.AudioRecord.STATE_INITIALIZED) {
            r.release()
            throw IllegalStateException("No microphone input.")
        }
        record = r
        running = true
        r.startRecording()
        thread = Thread({
            val buf = ShortArray(1024)
            while (running) {
                val n = r.read(buf, 0, buf.size)
                if (n <= 0) {
                    if (n < 0) break
                    continue
                }
                gauge.take(buf, n)?.let(onLevel)
                tee?.invoke(buf, n)
                onBuffer(buf, n)
            }
        }, "alma-mic").apply { start() }
    }

    fun stop() {
        if (!running) return
        running = false
        val r = record
        record = null
        try { r?.stop() } catch (_: Throwable) {}
        thread?.join(300)
        thread = null
        r?.release()
    }

    companion object {
        /** A copy of every buffer any tap reads, while set: the chat
         *  composer's hold-to-talk records the voice message from it while
         *  the engine hears the words. Called on the microphone thread. */
        @Volatile var tee: ((ShortArray, Int) -> Unit)? = null
    }
}

/** The phone's recognizer: its on-device one when it has it, which keeps
 *  the words on the phone, else the regular one. An on-device recognizer
 *  can be there without the reader's language: on an Honor phone with
 *  Google's service it closed each session at once with no audio heard,
 *  while other apps' voice input worked (GitHub #1030). Once it fails,
 *  the regular one is used until the app restarts. */
internal object SystemRecognizer {
    @Volatile private var skipOnDevice = false

    fun create(): Pair<SpeechRecognizer, Boolean> {
        val ctx = Platform.context
        if (!skipOnDevice && android.os.Build.VERSION.SDK_INT >= 31 && SpeechRecognizer.isOnDeviceRecognitionAvailable(ctx)) {
            try { return SpeechRecognizer.createOnDeviceSpeechRecognizer(ctx) to true } catch (_: Throwable) {}
        }
        return SpeechRecognizer.createSpeechRecognizer(ctx) to false
    }

    fun onDeviceFailed(error: Int) {
        skipOnDevice = true
        Log.app.error("dictation: the on-device recognizer failed (error $error); the phone's regular recognizer takes over")
    }
}

/** The microphone feeding the system recognizer. The recognizer ends a
 *  session at each pause, so the pipe starts the next one at once and
 *  keeps the words heard so far; callbacks arrive on the main thread. */
private class AudioPipe : DictationPipe {
    private var recognizer: SpeechRecognizer? = null
    /** The recognizer is the phone's on-device one. */
    private var onDevice = false
    private var stopped = false
    private var smoothed = 0.0
    /** Words from sessions that already ended. */
    private var committed = ""
    private var onText: (String) -> Unit = {}
    private var onLevel: (Double) -> Unit = {}
    private var onError: (String) -> Unit = {}
    private val locale: Locale = Locale.getDefault()
    private val spaced = locale.language !in setOf("zh", "ja", "ko", "th")

    override suspend fun start(onText: (String) -> Unit, onLevel: (Double) -> Unit, onError: (String) -> Unit) {
        this.onText = onText
        this.onLevel = onLevel
        this.onError = onError
        open()
        listen()
    }

    private fun open() {
        val (r, local) = SystemRecognizer.create()
        r.setRecognitionListener(listener)
        recognizer = r
        onDevice = local
    }

    private fun listen() {
        val intent = Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH).apply {
            putExtra(RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM)
            putExtra(RecognizerIntent.EXTRA_LANGUAGE, locale.toLanguageTag())
            putExtra(RecognizerIntent.EXTRA_PARTIAL_RESULTS, true)
            putExtra(RecognizerIntent.EXTRA_PREFER_OFFLINE, true)
            if (android.os.Build.VERSION.SDK_INT >= 33) putExtra(RecognizerIntent.EXTRA_ENABLE_FORMATTING, RecognizerIntent.FORMATTING_OPTIMIZE_QUALITY)
        }
        recognizer?.startListening(intent)
    }

    private fun joined(partial: String): String {
        if (committed.isEmpty()) return partial
        if (partial.isEmpty()) return committed
        return if (spaced) "$committed $partial" else committed + partial
    }

    private val listener = object : RecognitionListener {
        override fun onReadyForSpeech(params: Bundle?) {}
        override fun onBeginningOfSpeech() {}
        override fun onRmsChanged(rmsdB: Float) {
            if (stopped) return
            // The recognizer reports roughly -2…10 dB; map speech onto 0…1.
            val norm = min(1.0, max(0.0, (rmsdB + 2.0) / 12.0))
            smoothed = smoothed * 0.6 + norm * 0.4
            onLevel(smoothed)
        }
        override fun onBufferReceived(buffer: ByteArray?) {}
        override fun onEndOfSpeech() {}

        override fun onError(error: Int) {
            if (stopped) return
            when (error) {
                // A pause with nothing said: keep listening.
                SpeechRecognizer.ERROR_NO_MATCH, SpeechRecognizer.ERROR_SPEECH_TIMEOUT -> listen()
                SpeechRecognizer.ERROR_INSUFFICIENT_PERMISSIONS ->
                    onError(if (Dictation.authorized()) Dictation.RECOGNIZER_DENIED else "Allow Alma to use the microphone in Settings.")
                SpeechRecognizer.ERROR_AUDIO -> onError("No microphone input.")
                SpeechRecognizer.ERROR_RECOGNIZER_BUSY, SpeechRecognizer.ERROR_CLIENT -> {}
                else -> if (onDevice) {
                    // The on-device recognizer without this language (or
                    // not working at all): the phone's regular one, as other
                    // apps' voice input uses, takes over.
                    SystemRecognizer.onDeviceFailed(error)
                    recognizer?.let { try { it.destroy() } catch (_: Throwable) {} }
                    open()
                    listen()
                } else {
                    Log.app.error("dictation: the phone's recognizer failed (error $error)")
                    onError(Dictation.RECOGNIZER_FAILED)
                }
            }
        }

        override fun onResults(results: Bundle?) {
            if (stopped) return
            val text = results?.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION)?.firstOrNull().orEmpty()
            committed = joined(text)
            onText(committed)
            listen()
        }

        override fun onPartialResults(partialResults: Bundle?) {
            if (stopped) return
            val text = partialResults?.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION)?.firstOrNull() ?: return
            onText(joined(text))
        }

        override fun onEvent(eventType: Int, params: Bundle?) {}
    }

    override fun stop() {
        if (stopped) return
        stopped = true
        recognizer?.let {
            try { it.cancel() } catch (_: Throwable) {}
            try { it.destroy() } catch (_: Throwable) {}
        }
        recognizer = null
    }
}

// MARK: - The pill

/** What the reader sees while dictating: a small level meter, the words
 *  as they arrive, cancel and send. `prominent` puts it on dark chrome
 *  (the full-screen page); otherwise it sits in the keyboard bar.
 *  `sendSymbol`/`sendLabel`: what the round button does with the words —
 *  type them on the computer, or put them in a composer. */
@Composable
fun DictationPill(
    dictation: Dictation,
    onSend: (String) -> Unit,
    prominent: Boolean = false,
    modifier: Modifier = Modifier,
    sendSymbol: String = "arrow.up",
    sendLabel: String = "Type on the computer",
    /** Inside a composer's own glass: no capsule of its own. */
    plain: Boolean = false,
) {
    val reduceMotion = LocalReduceMotion.current
    val scope = androidx.compose.runtime.rememberCoroutineScope()
    val finishing = dictation.state == Dictation.State.Finishing
    val canSend = dictation.state == Dictation.State.Listening && (dictation.wordsAfter || dictation.transcript.trim().isNotEmpty())
    val fg = if (prominent) Color.White else Theme.Text.primary
    val fgDim = if (prominent) Color.White.copy(alpha = 0.55f) else Theme.Text.secondary
    val composer = Theme.Surface.composer

    Row(
        modifier
            .then(if (prominent || plain) Modifier else Modifier.clip(CircleShape).background(composer))
            .padding(vertical = 2.dp)
            .heightIn(min = 36.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        LevelMeter(
            level = dictation.level,
            active = dictation.state == Dictation.State.Listening,
            tint = if (prominent) Color.White else Theme.accent,
            modifier = Modifier.padding(start = 12.dp).size(22.dp, 18.dp),
        )

        Box(Modifier.weight(1f), contentAlignment = Alignment.CenterStart) {
            val state = dictation.state
            val empty = dictation.transcript.isEmpty()
            AnimatedContent(
                targetState = Triple(state::class, state, empty),
                transitionSpec = {
                    if (reduceMotion) fadeIn(androidx.compose.animation.core.snap()) togetherWith fadeOut(androidx.compose.animation.core.snap())
                    else fadeIn(Motion.snappy()) togetherWith fadeOut(Motion.snappy())
                },
                contentKey = { (k, s, e) -> if (s is Dictation.State.Failed) "failed" else "$k-$e" },
                label = "dictation-text",
            ) { (_, s, e) ->
                when (s) {
                    Dictation.State.Starting -> T("Starting…", IosFont.subheadline, fgDim, maxLines = 1)
                    Dictation.State.Finishing -> if (e) {
                        T("Finishing…", IosFont.subheadline, fgDim, maxLines = 1)
                    } else {
                        HeadTruncatedText(dictation.transcript, fgDim)
                    }
                    is Dictation.State.Failed -> T(s.message, IosFont.subheadline, Theme.Text.destructive, maxLines = 3)
                    else -> if (e) {
                        T("Listening…", IosFont.subheadline, fgDim, maxLines = 1)
                    } else {
                        HeadTruncatedText(dictation.transcript, fg)
                    }
                }
            }
        }

        Box(
            Modifier.size(30.dp).clip(CircleShape)
                .semantics { contentDescription = "Cancel dictation" }
                .pressable {
                    Haptics.selection()
                    dictation.cancel()
                },
            contentAlignment = Alignment.Center,
        ) { Sym("xmark", IosFont.footnote.semibold, fgDim) }

        val sendAlpha by animateFloatAsState(if (canSend || finishing) 1f else 0.35f, Motion.snappy(), label = "send-alpha")
        val onButton = if (prominent) Color(0xFF121212) else Color.White
        Box(
            Modifier.padding(end = 4.dp).size(30.dp)
                .semantics { contentDescription = sendLabel }
                .pressable(enabled = canSend) {
                    scope.launch {
                        val text = dictation.finish()
                        if (text.isEmpty()) return@launch
                        Haptics.impact(Haptics.Impact.Light)
                        onSend(text)
                    }
                }
                .alpha(sendAlpha)
                .clip(CircleShape)
                .background(if (prominent) Color.White else Theme.accent),
            contentAlignment = Alignment.Center,
        ) {
            if (finishing) {
                me.yetone.alma.design.Spinner(size = 16.dp, color = onButton)
            } else {
                Sym(sendSymbol, IosFont.footnote.bold, onButton)
            }
        }
    }
}

/** One line that keeps its end in view (`.truncationMode(.head)`): the
 *  newest words are the ones that matter while they arrive. */
@Composable
private fun HeadTruncatedText(text: String, color: Color) {
    androidx.compose.foundation.layout.BoxWithConstraints(Modifier.fillMaxWidth()) {
        val measurer = androidx.compose.ui.text.rememberTextMeasurer()
        val style = IosFont.subheadline
        val maxPx = constraints.maxWidth
        val shown = remember(text, maxPx) {
            fun fits(s: String) = measurer.measure(s, style, maxLines = 1, softWrap = false).size.width <= maxPx
            if (fits(text)) text else {
                // Binary search the longest tail that fits behind "…".
                var lo = 0
                var hi = text.length
                while (lo < hi) {
                    val mid = (lo + hi) / 2
                    if (fits("…" + text.substring(mid))) hi = mid else lo = mid + 1
                }
                "…" + text.substring(lo)
            }
        }
        T(shown, style, color, maxLines = 1, overflow = TextOverflow.Clip)
    }
}

/** Four thin bars that rise with the voice. */
@Composable
internal fun LevelMeter(level: Double, active: Boolean, tint: Color, modifier: Modifier = Modifier) {
    val weights = listOf(0.55, 1.0, 0.8, 0.4)
    Row(
        modifier.alpha(if (active) 1f else 0.5f).semantics { invisibleToUser() },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(3.dp, Alignment.CenterHorizontally),
    ) {
        for (i in 0 until 4) {
            val h = if (active) 4.0 + 14.0 * min(1.0, level * weights[i] + 0.1) else 4.0
            val height by animateDpAsState(h.dp, Motion.easeOut(120), label = "meter-$i")
            Box(Modifier.width(3.dp).height(height).clip(CircleShape).background(tint))
        }
    }
}

/** The microphone an empty composer offers where Send would be: a tap
 *  puts the keyboard away and starts `start` (see `rememberDictationStarter`),
 *  and a `DictationPill` takes the field's place. One for every composer —
 *  the Agents pane's and the conversation's — so voice input works the same
 *  way in both. `chrome` is the composer's own round button look. */
@Composable
fun DictateButton(start: () -> Unit, chrome: Modifier, symbolColor: Color) {
    val focusManager = androidx.compose.ui.platform.LocalFocusManager.current
    Box(
        chrome
            .pressable {
                Haptics.impact(Haptics.Impact.Light)
                focusManager.clearFocus()
                start()
            }
            .semantics { contentDescription = "Dictate" },
        contentAlignment = Alignment.Center,
    ) { Sym("mic.fill", IosFont.body.semibold, symbolColor) }
}

/** Asks for the microphone when needed, then starts `dictation`
 *  (`Task { await dictation.start() }` on iOS, where `start` asks itself). */
@Composable
fun rememberDictationStarter(dictation: Dictation): () -> Unit {
    val launcher = androidx.activity.compose.rememberLauncherForActivityResult(
        androidx.activity.result.contract.ActivityResultContracts.RequestPermission(),
    ) { _ -> dictation.start() }
    return remember(dictation, launcher) {
        {
            if (Dictation.authorized()) dictation.start()
            else launcher.launch(Manifest.permission.RECORD_AUDIO)
        }
    }
}
