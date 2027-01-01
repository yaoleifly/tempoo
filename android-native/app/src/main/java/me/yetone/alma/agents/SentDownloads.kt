package me.yetone.alma.agents

import android.content.Context
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalContext
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import java.io.File
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.app.SentKeepAlive
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.Backend
import me.yetone.alma.personal.byteSize
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.L10n
import me.yetone.alma.support.Log
import me.yetone.alma.support.sharedStateMapOf

/** One file on its way to the phone, wherever its card is by now. */
class SentDownload internal constructor(val key: String, val name: String) {
    enum class Phase { Running, Paused, Failed, Done }

    var phase by mutableStateOf(Phase.Done)
        internal set

    /** Bytes here, and of how many; 0 until the file is really coming. */
    var got by mutableStateOf(0L)
        internal set
    var total by mutableStateOf<Long?>(null)
        internal set
    var error by mutableStateOf<String?>(null)
        internal set

    internal var file: File? = null
    internal var startedAt = 0L

    /** Failed for want of a connection, not by the computer's answer. */
    internal var dropped = false
    internal var end = CompletableDeferred<File?>()
    internal var again: (() -> Unit)? = null
    internal val wake = kotlinx.coroutines.channels.Channel<Unit>(kotlinx.coroutines.channels.Channel.CONFLATED)

    /** "12.0 MB / 80.0 MB" */
    val progress: String?
        get() = if (got <= 0) null else total?.let { "${byteSize(got)} / ${byteSize(it)}" } ?: byteSize(got)
}

/**
 * The files agents sent, fetched by the app and not by the card tapped: the
 * chat can be left and the phone put away meanwhile (SentKeepAlive), a
 * dropped link is taken up again where it broke, and a card that is drawn
 * again finds its file on the way. Main thread only.
 */
object SentDownloads {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private val waits = longArrayOf(1_000, 2_000, 4_000, 8_000, 15_000, 30_000)
    private val items = sharedStateMapOf<String, SentDownload>()
    private val jobs = HashMap<String, Job>()
    private var store: SentStore? = null

    fun key(computer: String?, route: String) = computer.orEmpty() + "\n" + route
    operator fun get(key: String): SentDownload? = items[key]

    /** Those on their way now. */
    val running: List<SentDownload> get() = items.values.filter { it.phase == SentDownload.Phase.Running }

    /** Starts the file or goes on with it; one already on its way is left at that.
     *  `patient`: a computer that can't be reached is tried again from the first. */
    fun start(context: Context, key: String, name: String, route: String, patient: Boolean = false, backend: () -> Backend?): SentDownload {
        val app = context.applicationContext
        val kept = store ?: SentStore(File(app.cacheDir, "share/sent")).also { store = it }
        val item = items.getOrPut(key) { SentDownload(key, name) }
        if (item.phase == SentDownload.Phase.Running) return item
        item.phase = SentDownload.Phase.Running
        item.error = null
        item.dropped = false
        item.startedAt = System.currentTimeMillis()
        val run = CompletableDeferred<File?>()
        item.end = run
        val before = jobs[key]
        item.again = { start(app, key, name, route, patient = true, backend) }
        jobs[key] = scope.launch {
            // One held a moment ago may still be closing the same file.
            before?.join()
            try {
                val file = whole(kept, item, route, patient, backend)
                item.file = file
                item.phase = SentDownload.Phase.Done
                item.got = 0
                item.total = null
                val busy = running.map { it.key } + key
                scope.launch(Dispatchers.IO) { runCatching { kept.trim(busy) } }
            } catch (e: Throwable) {
                if (item.end === run && item.phase == SentDownload.Phase.Running) {
                    item.dropped = e !is AgentError
                    if (!item.dropped) item.got = 0
                    item.error = if (e is AgentError) e.message else ErrorText.of(e, "Couldn't open")
                    item.phase = SentDownload.Phase.Failed
                    Log.app.info("sent file stopped at ${item.got}: ${e.javaClass.simpleName}")
                }
            } finally {
                run.complete(item.file.takeIf { item.end === run && item.phase == SentDownload.Phase.Done })
                SentKeepAlive.changed(app)
            }
        }
        SentKeepAlive.changed(app)
        return item
    }

    /** The same for a file of the computer a page belongs to (null: the one on
     *  screen), over whichever connection it has by then. */
    fun start(context: Context, name: String, route: String, computer: String?, app: AppModel?): SentDownload {
        val on = computer ?: app?.pairing?.id
        return start(context, key(on, route), name, route) { on(app, on) }
    }

    private suspend fun whole(store: SentStore, item: SentDownload, route: String, patient: Boolean, backend: () -> Backend?): File {
        var failures = 0
        var moved = patient
        while (true) {
            var base = -1L
            var last = -1L
            val meter = Meter { got, total ->
                scope.launch {
                    if (item.phase == SentDownload.Phase.Running) {
                        item.got = got
                        item.total = total
                    }
                }
            }
            try {
                return store.fetch(item.key, item.name, AlmaApi.isImmutable(route), { h ->
                    withContext(Dispatchers.Main.immediate) { backend() ?: throw AgentError("Couldn't open") }.stream("GET", route, h)
                }) { got, total ->
                    if (base < 0) base = got
                    last = got
                    meter(got, total)
                }
            } catch (e: AgentError) {
                throw e
            } catch (e: Throwable) {
                currentCoroutineContext().ensureActive()
                // A computer that never answered isn't waited for: the card says so at once.
                if (base >= 0) {
                    moved = true
                    // What came since the meter last told: [resume] goes by it.
                    item.got = last
                }
                if (last > base) failures = 0
                if (!moved || failures == waits.size) throw if (e is CancellationException) java.io.IOException(e.message) else e
                // The app coming back to the screen doesn't wait it out.
                withTimeoutOrNull(waits[failures++]) { item.wake.receive() }
            }
        }
    }

    /** What came stays; [start] goes on from there. */
    fun pause(item: SentDownload) {
        if (item.phase != SentDownload.Phase.Running) return
        item.phase = SentDownload.Phase.Paused
        jobs[item.key]?.cancel()
    }

    /** The app is on the screen again: what lost its connection while away goes on. */
    fun resume() {
        val now = System.currentTimeMillis()
        for (i in items.values.toList()) when (i.phase) {
            SentDownload.Phase.Running -> i.wake.trySend(Unit)
            SentDownload.Phase.Failed -> if (i.dropped && i.got > 0 && now - i.startedAt < 24 * 3600_000L) i.again?.invoke()
            else -> {}
        }
    }

    /** Tells of the progress five times a second, not with every piece. */
    private class Meter(private val tell: (Long, Long?) -> Unit) : (Long, Long?) -> Unit {
        private var last = 0L
        override fun invoke(got: Long, total: Long?) {
            val now = System.nanoTime() / 1_000_000
            if (got != total && now - last < 200) return
            last = now
            tell(got, total)
        }
    }
}

/** What a card of a sent file shows and does. */
class SentFileTap internal constructor(val busy: Boolean, val note: String?, val failed: Boolean, val tap: () -> Unit)

/**
 * A card's file: a tap fetches it and opens it when it is here, a tap while
 * it comes holds it, and the next one goes on. It opens by itself only when
 * the card tapped is still there to see it, with `open` when it isn't for
 * another app to show.
 */
@Composable
fun rememberSentFile(
    route: String?,
    path: String,
    computer: String?,
    open: (suspend (File) -> Unit)? = null,
    backend: () -> Backend?,
): SentFileTap {
    val app = LocalApp.current
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val life = LocalLifecycleOwner.current.lifecycle
    var none by remember(route) { mutableStateOf(false) }
    val on = computer ?: app?.pairing?.id
    val item = route?.let { SentDownloads[SentDownloads.key(on, it)] }
    val running = item?.phase == SentDownload.Phase.Running
    val note = when (item?.phase) {
        SentDownload.Phase.Running -> item.progress
        SentDownload.Phase.Paused -> item.progress?.let { L10n.tr("Paused") + " · " + it }
        SentDownload.Phase.Failed -> item.error
        else -> if (none) "Couldn't open" else null
    }
    return SentFileTap(running, note, none || item?.phase == SentDownload.Phase.Failed) tap@{
        if (route == null) return@tap
        val key = SentDownloads.key(on, route)
        SentDownloads[key]?.takeIf { it.phase == SentDownload.Phase.Running }?.let {
            // The second half of a double tap isn't a wish to stop.
            if (System.currentTimeMillis() - it.startedAt > 600) SentDownloads.pause(it)
            return@tap
        }
        val first = backend()
        none = first == null
        if (first == null) {
            Haptics.notify(Haptics.Notify.Error)
            return@tap
        }
        val item = SentDownloads.start(context, key, HerdrSent.name(path), route) { on(app, on) ?: first }
        scope.launch {
            val file = item.end.await()
            if (file != null) {
                if (life.currentState.isAtLeast(Lifecycle.State.STARTED)) open?.invoke(file) ?: HerdrSent.open(context, file)
            } else if (item.phase == SentDownload.Phase.Failed) Haptics.notify(Haptics.Notify.Error)
        }
    }
}

/** The connection to that computer as it is now: a switch or a new pairing makes another. */
private fun on(app: AppModel?, computer: String?): Backend? = when {
    app == null || computer == null -> null
    app.pairing?.id == computer -> app.backend
    else -> app.peerAgents[computer]?.backend
}
