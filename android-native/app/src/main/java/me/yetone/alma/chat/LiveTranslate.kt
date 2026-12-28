package me.yetone.alma.chat

// Live translation of agent output, under each finished block of Alma Chat
// and herdr replies (iOS: Chat/LiveTranslate.swift). The block cutting is a
// port of src/lib/liveTranslateChunks.ts and must cut the same text into the
// same blocks: the Mac caches translations by block text, so a block the
// desktop already paid for is free here. LiveTranslateTest runs the shared
// golden file against it.

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.size
import androidx.compose.ui.Alignment
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Job
import kotlinx.coroutines.MainScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull
import me.yetone.alma.design.Motion
import me.yetone.alma.networking.Backend
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.Log
import me.yetone.alma.support.sharedStateMapOf
import me.yetone.alma.support.sharedStateOf

/**
 * A finished reply's blocks and which of them are in another language, kept
 * by text across compositions: each visible reply worked both out again
 * (regexes over every block) every time its chat was opened (postmortem/385).
 */
internal object LiveProseMemo {
    private class Entry(val blocks: List<LiveBlock>) {
        var source: String? = null
        var target: String? = null
        var foreign: List<String> = emptyList()
    }

    private val entries = object : LinkedHashMap<String, Entry>(64, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<String, Entry>?) = size > 400
    }

    private fun entry(text: String): Entry = synchronized(entries) {
        entries[text] ?: Entry(LiveChunks.blocks(text, false)).also { entries[text] = it }
    }

    fun blocks(text: String): List<LiveBlock> = entry(text).blocks

    fun foreign(text: String, source: String, target: String): List<String> {
        val e = entry(text)
        synchronized(entries) { if (e.source == source && e.target == target) return e.foreign }
        val out = e.blocks.filter { it.done && it.translate && LiveChunks.foreign(it.text, target, source) }.map { it.text }
        synchronized(entries) { e.source = source; e.target = target; e.foreign = out }
        return out
    }
}

data class LiveBlock(
    /** The block's markdown, trimmed: what is sent and the cache key. */
    val text: String,
    /** First and last line (0-based, inclusive). */
    val start: Int,
    val end: Int,
    /** Finished: something follows it, or the reply is. */
    val done: Boolean,
    /** Prose worth asking the server about; it tells the language. */
    val translate: Boolean,
)

object LiveChunks {
    private val fence = Regex("^ {0,3}(`{3,}|~{3,})")
    private val heading = Regex("^ {0,3}#{1,6}(\\s|$)")
    private val item = Regex("^\\s*([-*+]|\\d{1,9}[.)])\\s+\\S")
    private val quote = Regex("^ {0,3}>")
    private val table = Regex("^\\s*\\|")
    private val rule = Regex("^ {0,3}([-*_])(\\s*\\1){2,}\\s*$")
    private val html = Regex("^\\s*</?[A-Za-z][^>]*>\\s*$")
    private val error = Regex(
        "^\\s*(?:(?:error|fatal|panic|warning|exception)(?:\\[[^\\]]*\\])?:|Traceback \\(most recent call last\\)|[A-Za-z_.]*(?:Error|Exception):|at\\s+\\S+\\s+\\(.*:\\d+(?::\\d+)?\\)\\s*$)",
        RegexOption.IGNORE_CASE,
    )
    private val strips = listOf(
        Regex("`+[^`]*`+") to " ",
        Regex("\\]\\([^)]*\\)") to "]",
        Regex("https?://\\S+") to " ",
        Regex("(?:^|\\s)(?:~|\\.{1,2})?/[^\\s]*") to " ",
        Regex("[A-Za-z0-9_.-]+\\.[A-Za-z]{1,5}(?::\\d+)?\\b") to " ",
    )

    private enum class Kind { Para, Heading, Item, Quote, Skip }

    private fun kind(line: String): Kind = when {
        heading.containsMatchIn(line) -> Kind.Heading
        rule.containsMatchIn(line) || table.containsMatchIn(line) || html.containsMatchIn(line) -> Kind.Skip
        item.containsMatchIn(line) -> Kind.Item
        quote.containsMatchIn(line) -> Kind.Quote
        else -> Kind.Para
    }

    fun worthTranslating(text: String): Boolean {
        val lines = text.split("\n").filter { it.trim().isNotEmpty() }
        if (lines.isEmpty()) return false
        if (lines.all { error.containsMatchIn(it) }) return false
        var prose = text
        for ((re, with) in strips) prose = re.replace(prose, Regex.escapeReplacement(with))
        var letters = 0
        prose.codePoints().forEach { if (isLetter(it)) letters++ }
        return letters >= 3
    }

    /**
     * Whether a block reads as written in another language than [target]
     * (and in [source], when one is set): the computer's own test
     * ([LiveLangDetect.shouldTranslate]), so a block that gets a translate
     * button is one the computer translates (iOS LiveTranslator.wouldTranslate
     * is the same).
     */
    fun foreign(text: String, target: String, source: String = LiveLang.AUTO): Boolean =
        LiveLangDetect.shouldTranslate(text, source, target)

    /** Latin (with accents), CJK, kana, Hangul; the server tells which language. */
    fun isLetter(c: Int): Boolean =
        c in 65..90 || c in 97..122 || (c in 0xc0..0x24f && c != 0xd7 && c != 0xf7) ||
            c in 0x3040..0x30ff || c in 0x3400..0x9fff || c in 0xac00..0xd7af || c in 0xf900..0xfaff

    /**
     * A text cut at its blank lines, code fences kept whole: the thinking is
     * drawn a paragraph at a time while it is translated ([LiveThinking]).
     */
    fun paragraphs(source: String): List<String> {
        val out = ArrayList<String>()
        val cur = ArrayList<String>()
        var fenceCh = ' '
        var fenceLen = 0
        fun close() {
            if (cur.isNotEmpty()) out += cur.joinToString("\n")
            cur.clear()
        }
        for (line in source.split("\n")) {
            val bare = line.trim()
            val ch = bare.firstOrNull() ?: ' '
            val run = if (ch == '`' || ch == '~') bare.takeWhile { it == ch }.length else 0
            if (fenceLen > 0) {
                if (ch == fenceCh && run >= fenceLen && run == bare.length) fenceLen = 0
            } else if (run >= 3) {
                fenceCh = ch
                fenceLen = run
            } else if (bare.isEmpty()) {
                close()
                continue
            }
            cur += line
        }
        close()
        return out
    }

    fun blocks(source: String, streaming: Boolean): List<LiveBlock> {
        val lines = source.split("\n")
        val out = ArrayList<LiveBlock>()
        var cur: Triple<Kind, Int, Int>? = null
        var fenceCh = ' '
        var fenceLen = 0
        var inFence = false
        fun close(followed: Boolean) {
            val c = cur ?: return
            val text = lines.subList(c.second, c.third + 1).joinToString("\n").trim()
            if (text.isNotEmpty() && c.first != Kind.Skip) out += LiveBlock(text, c.second, c.third, followed, worthTranslating(text))
            cur = null
        }
        for ((i, line) in lines.withIndex()) {
            val m = fence.find(line)?.groupValues?.get(1)
            if (inFence) {
                if (m != null && m[0] == fenceCh && m.length >= fenceLen && line.trim() == m) inFence = false
                continue
            }
            if (m != null) {
                close(true)
                fenceCh = m[0]; fenceLen = m.length; inFence = true
                continue
            }
            if (line.isBlank()) { close(true); continue }
            val k = kind(line)
            val c = cur
            if (c != null) {
                val joins = when (k) {
                    Kind.Para -> c.first != Kind.Heading && c.first != Kind.Skip
                    Kind.Quote -> c.first == Kind.Quote
                    Kind.Skip -> c.first == Kind.Skip
                    else -> false
                }
                if (joins) { cur = Triple(c.first, c.second, i); continue }
                close(true)
            }
            cur = Triple(k, i, i)
        }
        cur?.let { c -> close(!streaming || (c.third < lines.size - 1 && c.first == Kind.Heading)) }
        return out
    }
}

enum class LiveMode(val label: String) {
    Original("Original"), Translation("Translation"), Bilingual("Bilingual");

    companion object {
        fun of(raw: String?) = entries.firstOrNull { it.name.lowercase() == raw } ?: Original
    }
}

/** A language live translation reads or writes (electron/live-translate.ts SOURCES / TARGETS). */
data class LiveLang(val code: String, val name: String) {
    companion object {
        const val AUTO = "auto"
        const val DEFAULT_TARGET = "zh-Hans"
        val targets = listOf(
            LiveLang("zh-Hans", "简体中文"), LiveLang("zh-Hant", "繁體中文"), LiveLang("ja", "日本語"),
            LiveLang("ko", "한국어"), LiveLang("en", "English"), LiveLang("fr", "Français"),
            LiveLang("de", "Deutsch"), LiveLang("es", "Español"),
        )
        val sources: List<LiveLang> get() = listOf(LiveLang(AUTO, me.yetone.alma.support.L10n.tr("Auto-detect"))) + listOf(
            LiveLang("en", "English"), LiveLang("zh-Hans", "简体中文"), LiveLang("zh-Hant", "繁體中文"),
            LiveLang("ja", "日本語"), LiveLang("ko", "한국어"), LiveLang("es", "Español"),
            LiveLang("fr", "Français"), LiveLang("de", "Deutsch"),
        )

        /** The source is the target: nothing to translate, the feature is off. */
        fun same(source: String, target: String) = source != AUTO && source == target

        fun name(code: String): String = (sources + targets).firstOrNull { it.code == code }?.name ?: code
    }
}

/** The model the computer translates with, and which setting it comes from (GET /api/translate/live/model). */
data class LiveModelInfo(val model: String?, val from: String?) {
    /** The computer has nothing to translate with. */
    val missing: Boolean get() = model.isNullOrEmpty()

    companion object {
        fun from(json: JsonValue?) = LiveModelInfo(json?.get("model")?.string, json?.get("from")?.string)
    }
}

/**
 * Queues the blocks on screen, sends them to the computer in small batches
 * (two at a time), and keeps what comes back for the session. Blocks gone
 * from the screen leave the queue, and a batch nobody waits for any more is
 * cancelled. Failures leave the original showing, silently.
 */
object LiveTranslator {
    const val MODE_KEY = "liveTranslation.mode"
    const val EMPHASIS_KEY = "liveTranslation.emphasis"
    const val SOURCE_KEY = "liveTranslation.source"
    const val TARGET_KEY = "liveTranslation.target"
    private const val MAX_BATCH = 12
    private const val MAX_CHARS = 4000
    private const val MAX_IN_FLIGHT = 2
    private const val RETRY_MS = 120_000L

    // Set by choose; the unit tests set it directly (no Defaults there).
    var mode by sharedStateOf(LiveMode.of(runCatching { Defaults.string(MODE_KEY) }.getOrNull()))
        internal set

    /**
     * Bilingual: the translation is the text to read and the original the
     * faded one, instead of the other way round (X: @Tinwung11). This
     * phone's, as the mode is.
     */
    var translationFirst by sharedStateOf(runCatching { Defaults.string(EMPHASIS_KEY) }.getOrNull() == "translation")
        internal set

    /**
     * The languages, the computer's (Settings → Chat → Live translation there
     * and here write the same liveTranslation settings); kept here too for
     * when it is away.
     */
    var source by sharedStateOf(runCatching { Defaults.string(SOURCE_KEY) }.getOrNull() ?: LiveLang.AUTO)
        private set
    var target by sharedStateOf(runCatching { Defaults.string(TARGET_KEY) }.getOrNull() ?: LiveLang.DEFAULT_TARGET)
        private set
    /** The model the computer translates with; null until it says. */
    var model by sharedStateOf<LiveModelInfo?>(null)
        private set

    val same: Boolean get() = LiveLang.same(source, target)
    /** Translating at all: a mode on, and two different languages. */
    val active: Boolean get() = active(mode, source, target)

    fun active(mode: LiveMode, source: String, target: String) = mode != LiveMode.Original && !LiveLang.same(source, target)

    /** Translations got this session, by block text. */
    val got = sharedStateMapOf<String, String>()
    /**
     * Blocks that need no translating (already the target language, not the
     * source), as [LiveLangDetect] says before asking or the computer says
     * in its answer: never asked again, shown as they are.
     */
    private val skip = HashSet<String>()
    /**
     * Blocks asked for (queued or in a batch out) with nothing back yet, as
     * state: [isTranslating] reads it while a view draws.
     */
    private val asking = sharedStateMapOf<String, Unit>()
    /**
     * Blocks the reader translated with the button under them while
     * translation is off (LiveProseOnDemand): asked for whatever the mode.
     */
    val asked = sharedStateMapOf<String, Unit>()

    private val scope = MainScope()
    private var backend: Backend? = null
    private val interest = HashMap<String, Int>()
    private val queue = ArrayList<String>()
    private val pending = HashSet<String>()
    private val failedAt = HashMap<String, Long>()
    private val batches = HashMap<Int, Pair<List<String>, Job>>()
    private var nextBatch = 0
    private var flushJob: Job? = null
    private var unsupported = false
    /** attach's read of the computer's languages (the shot tests wait for it). */
    internal var settingsJob: Job? = null
        private set

    fun choose(m: LiveMode) {
        if (m == mode) return
        mode = m
        Defaults.set(MODE_KEY, m.name.lowercase())
        if (m == LiveMode.Original) dropAll()
        Log.translate.info("mode → ${m.name.lowercase()}")
    }

    fun emphasize(translation: Boolean) {
        translationFirst = translation
        Defaults.set(EMPHASIS_KEY, if (translation) "translation" else "original")
    }

    fun attach(b: Backend?) {
        dropAll()
        backend = b
        unsupported = false
        model = null
        if (b == null) return
        settingsJob = scope.launch {
            // The computer's languages.
            val lt = runCatching { b.get("/api/settings") }.getOrNull()?.takeIf { it.isOK }?.json?.get("liveTranslation")
            if (backend === b && lt != null) adopt(lt.get("source")?.string, lt.get("target")?.string)
        }
        refreshModel()
    }

    /** Asks the computer which model it translates with (Settings shows it). */
    fun refreshModel() {
        val b = backend ?: return
        scope.launch {
            val r = runCatching { b.get("/api/translate/live/model") }.getOrNull()?.takeIf { it.isOK } ?: return@launch
            if (backend === b) model = LiveModelInfo.from(r.json)
        }
    }

    /** Settings: the languages, here and on the computer. */
    fun setLanguages(source: String, target: String) {
        adopt(source, target)
        val b = backend ?: return
        scope.launch {
            val body = JsonValue.Obj(mapOf("liveTranslation" to JsonValue.Obj(mapOf("source" to JsonValue.Str(source), "target" to JsonValue.Str(target)))))
            runCatching { b.put("/api/settings", body) }
        }
    }

    /** The languages here only; [setLanguages] also tells the computer. */
    internal fun adopt(newSource: String?, newTarget: String?) {
        val s = newSource?.ifEmpty { null } ?: source
        val t = newTarget?.ifEmpty { null } ?: target
        if (s == source && t == target) return
        source = s
        target = t
        Defaults.set(SOURCE_KEY, s)
        Defaults.set(TARGET_KEY, t)
        // Every translation was into the old target: start over.
        dropAll()
        got.clear()
        skip.clear()
        failedAt.clear()
        Log.translate.info("languages → $s > $t${if (LiveLang.same(s, t)) " (the same: off)" else ""}")
    }

    /** What the computer said of a batch, as [send] takes it in; the count not to translate, failed. */
    internal fun take(texts: List<String>, translations: List<String?>, skipped: List<Boolean>): Pair<Int, Int> {
        var none = 0
        var failed = 0
        for ((i, t) in texts.withIndex()) {
            val tr = translations.getOrNull(i)
            asking.remove(t)
            when {
                skipped.getOrNull(i) == true -> { skip += t; none++ }
                !tr.isNullOrEmpty() -> got[t] = tr
                else -> { failedAt[t] = System.currentTimeMillis(); failed++ }
            }
        }
        return none to failed
    }

    fun isSkipped(text: String) = text in skip

    /** The button under a block: translate these, or put the translation away. */
    fun ask(texts: List<String>) {
        texts.forEach { asked[it] = Unit; failedAt.remove(it) }
    }

    fun unask(texts: List<String>) {
        texts.forEach { asked.remove(it) }
    }

    /**
     * Asked for and on its way: the original shimmers until its translation
     * comes back. Not while it is still being written (it isn't asked for
     * yet), nor once it failed or needs no translating.
     */
    fun isTranslating(text: String) = asking.containsKey(text) && !got.containsKey(text) && text !in skip

    /** Not translated, skipped, on its way, or failed a moment ago. */
    internal fun needsAsking(t: String, now: Long = System.currentTimeMillis()): Boolean {
        if (got.containsKey(t) || t in skip || t in pending || t in queue) return false
        val failed = failedAt[t] ?: return true
        return now - failed >= RETRY_MS
    }

    /** The body of POST /api/translate/live. */
    fun request(texts: List<String>, source: String, target: String): JsonValue = JsonValue.Obj(mapOf(
        "segments" to JsonValue.Arr(texts.map { JsonValue.Str(it) }),
        "source" to JsonValue.Str(source),
        "target" to JsonValue.Str(target),
    ))

    /** The view showing [texts] is on screen. */
    fun want(texts: List<String>) {
        if ((!active && !texts.all { asked.containsKey(it) }) || backend == null || unsupported || texts.isEmpty()) return
        var hits = 0
        for (t in texts) {
            interest[t] = (interest[t] ?: 0) + 1
            if (got.containsKey(t)) { hits++; continue }
            // Already in the target (or not in the source, or nothing to
            // translate): the server would skip it, so it is skipped here
            // before it is ever asked for or shimmers.
            if (t !in skip && !LiveLangDetect.shouldTranslate(t, source, target)) { skip += t; continue }
            if (needsAsking(t)) { queue += t; asking[t] = Unit }
        }
        if (hits > 0) Log.translate.debug("$hits block(s) from this session's cache, no request")
        scheduleFlush()
    }

    /** The view showing [texts] is gone. */
    fun release(texts: List<String>) {
        for (t in texts) {
            val n = (interest[t] ?: 0) - 1
            if (n > 0) interest[t] = n else interest.remove(t)
        }
        queue.removeAll { (interest[it] ?: 0) == 0 }
        for ((id, b) in batches.toList()) {
            if (b.first.none { (interest[it] ?: 0) > 0 }) {
                b.second.cancel()
                batches.remove(id)
                b.first.forEach { pending.remove(it) }
                Log.translate.info("cancelled a batch of ${b.first.size} block(s) no longer on screen")
            }
        }
        asking.keys.filter { it !in queue && it !in pending }.forEach { asking.remove(it) }
    }

    private fun dropAll() {
        flushJob?.cancel(); flushJob = null
        batches.values.forEach { it.second.cancel() }
        batches.clear(); queue.clear(); pending.clear(); asking.clear()
    }

    private fun scheduleFlush() {
        if (flushJob != null || queue.isEmpty()) return
        flushJob = scope.launch {
            delay(250)
            flushJob = null
            flush()
        }
    }

    private fun flush() {
        while (batches.size < MAX_IN_FLIGHT && queue.isNotEmpty()) {
            val batch = ArrayList<String>()
            var chars = 0
            while (queue.isNotEmpty() && batch.size < MAX_BATCH && (batch.isEmpty() || chars + queue[0].length <= MAX_CHARS)) {
                val t = queue.removeAt(0)
                chars += t.length
                batch += t
            }
            send(batch)
        }
    }

    private fun send(texts: List<String>) {
        val b = backend ?: return
        pending += texts
        val id = nextBatch++
        val started = System.currentTimeMillis()
        val src = source
        val dst = target
        val job = scope.launch {
            val r = withTimeoutOrNull(30_000) { runCatching { b.post("/api/translate/live", request(texts, src, dst)) }.getOrNull() }
            if (batches.remove(id) == null) return@launch
            texts.forEach { pending.remove(it); asking.remove(it) }
            // The languages changed while it was out: it was for the old ones.
            if (backend !== b || source != src || target != dst) return@launch
            if (r?.status == 404) {
                unsupported = true
                Log.translate.info("this computer's Alma has no live translation; showing originals")
                return@launch
            }
            val json = r?.takeIf { it.isOK }?.json
            val list = json?.get("translations")?.array?.takeIf { it.size == texts.size }
            val skipped = json?.get("skipped")?.array?.takeIf { it.size == texts.size }?.map { it.bool ?: false }
            val (none, failed) = take(texts, texts.indices.map { list?.getOrNull(it)?.string }, skipped ?: texts.map { false })
            val hits = json?.get("hits")?.int ?: 0
            val translated = texts.size - none - failed - hits
            Log.translate.info("${texts.size} block(s) $src > $dst: $none not to translate, $hits from the server's cache, $translated translated, $failed failed, ${System.currentTimeMillis() - started}ms")
            flush()
        }
        batches[id] = texts to job
    }
}

/** Set by the chat views whose assistant text may be translated. */
val LocalLiveTranslatable = compositionLocalOf { false }

/**
 * The model's thinking, where it is open: plain quiet words. With live
 * translation on, each paragraph has its translation under it (or in its
 * place), as on desktop (Discord: jujuxia). No translate button with it off:
 * thinking is read in passing, and one under every thought would be clutter.
 * [live]: still being written, where the caller knows it; an agent's chat only
 * sees its text grow, which is told from the text itself.
 */
@Composable
internal fun LiveThinking(text: String, live: Boolean, style: TextStyle, color: Color) {
    if (!LiveTranslator.active) { ThinkingWords(text, style, color); return }
    // The text as it last stood still; null until first seen.
    var settled by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(if (live) null else text) {
        if (live) return@LaunchedEffect
        if (settled != null) delay(LiveCompose.SETTLE_MS)
        settled = text
    }
    val writing = live || (settled != null && settled != text)
    val parts = remember(text) { LiveChunks.paragraphs(text) }
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        parts.forEachIndexed { i, part ->
            key(i) { ThinkingParagraph(part, writing && i == parts.lastIndex, style, color) }
        }
    }
}

/** One paragraph of it: skipped while its own words stand, whatever comes below. */
@Composable
private fun ThinkingParagraph(text: String, live: Boolean, style: TextStyle, color: Color) {
    CompositionLocalProvider(LocalLiveTranslatable provides true) {
        LiveProse(text, live, render = { words, _ -> ThinkingWords(words, style, color) }) { ThinkingWords(text, style, color) }
    }
}

/**
 * Not through `T`: that looks the string up in the UI-language table and
 * caches it, so in Chinese every streamed token parsed and kept one more copy
 * of the whole growing text.
 */
@Composable
private fun ThinkingWords(text: String, style: TextStyle, color: Color) {
    androidx.compose.material3.Text(text, color = color, style = style)
}

/**
 * A prose block of an assistant reply ([text]), with its translation under it
 * or in its place. Outside a chat, or with translation off, it is [original]
 * alone. [render] draws markdown (muted: the quieter look under the original).
 */
@Composable
fun LiveProse(text: String, live: Boolean, render: @Composable (String, Boolean) -> Unit, original: @Composable () -> Unit) {
    val mode = LiveTranslator.mode
    if (LocalLiveTranslatable.current && !LiveTranslator.active && !LiveTranslator.same) { LiveProseOnDemand(text, live, render, original); return }
    if (!LocalLiveTranslatable.current || !LiveTranslator.active) { original(); return }
    // The text as it last stood still for LiveCompose.SETTLE_MS; null until
    // first seen (a reply seen first is settled). A herdr reply grows without
    // `live`, so one still changing holds its last block back: it may be half
    // a sentence.
    var settled by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(text) {
        if (settled == null) settled = text
        else { delay(LiveCompose.SETTLE_MS); settled = text }
    }
    val writing = settled != null && settled != text
    val blocks = remember(text, live, writing) { LiveChunks.blocks(text, live || writing) }
    val wanted = remember(blocks) { blocks.filter { it.done && it.translate }.map { it.text } }
    // New languages start the store over: ask again for what is on screen.
    DisposableEffect(wanted, LiveTranslator.source, LiveTranslator.target) {
        LiveTranslator.want(wanted)
        onDispose { LiveTranslator.release(wanted) }
    }
    val got = wanted.mapNotNull { t -> LiveTranslator.got[t]?.let { t to it } }.toMap()
    // A translation fades in only when it came while the block was on
    // screen: one already in the session's store when the block was first
    // seen (a chat opened again) is just there. New languages start over.
    val stored = remember(LiveTranslator.source, LiveTranslator.target) { HashMap<String, Boolean>() }
    for (t in wanted) stored.getOrPut(t) { LiveTranslator.got.containsKey(t) }
    val fresh = got.keys.any { stored[it] == false }
    if (mode == LiveMode.Translation && got.isNotEmpty()) {
        LiveFadeIn(fresh) { render(LiveCompose.replacing(text, blocks, got), false) }
        return
    }
    // On its way to the computer: the original shimmers, a little dimmed,
    // and comes back to full when the translation is in (or failed). The dim
    // waits out the batch delay and a quick cached answer, as on desktop, so
    // a fast translation never flashes; the band only runs over dimmed text.
    val translating = wanted.any { LiveTranslator.isTranslating(it) }
    // Faded for good once there is a translation to read instead: it goes on
    // from the dim of the wait. Not a list with items in the target language
    // already: they have no translation, the original is where they are read.
    val swap = mode == LiveMode.Bilingual && LiveTranslator.translationFirst
    val faded = swap && got.isNotEmpty() && wanted.none { LiveTranslator.isSkipped(it) }
    val rest by animateFloatAsState(
        if (translating || faded) TRANSLATING_REST else 1f,
        if (translating) tween(250, delayMillis = 450, easing = Motion.enter) else tween(150, easing = Motion.enter),
        label = "liveRest",
    )
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Box(Modifier.shimmer(translating && rest < 0.999f, rest)) { original() }
        if (mode == LiveMode.Bilingual && got.isNotEmpty()) {
            LiveFadeIn(fresh) {
                if (swap) render(LiveCompose.joined(blocks, got), false)
                else Row(Modifier.height(IntrinsicSize.Min)) {
                    Box(Modifier.width(2.dp).fillMaxHeight().background(me.yetone.alma.design.Sys.secondaryLabel.copy(alpha = 0.25f), RoundedCornerShape(1.dp)))
                    Box(Modifier.padding(start = 10.dp)) { render(LiveCompose.joined(blocks, got), true) }
                }
            }
        }
    }
}

/**
 * Translation off: prose in another language than the target gets a small
 * translate button under it, and its translation shows under it on a tap (a
 * second tap puts it away). Asked for by Been on Discord: the long-press mode
 * was hard to find. iOS: LiveProseOnDemand in Chat/LiveTranslate.swift.
 */
@Composable
private fun LiveProseOnDemand(text: String, live: Boolean, render: @Composable (String, Boolean) -> Unit, original: @Composable () -> Unit) {
    val source = LiveTranslator.source
    val target = LiveTranslator.target
    // Still being written: no button until it stands.
    val foreign = remember(text, live, source, target) { if (live) emptyList() else LiveProseMemo.foreign(text, source, target) }
    val blocks = remember(text, live, foreign) { if (live || foreign.isEmpty()) emptyList() else LiveProseMemo.blocks(text) }
    // Read while drawing: a skip comes back with `asking` cleared, which redraws this.
    val open = foreign.filter { !LiveTranslator.isSkipped(it) }
    val on = open.isNotEmpty() && open.all { LiveTranslator.asked.containsKey(it) }
    val got = open.mapNotNull { t -> LiveTranslator.got[t]?.let { t to it } }.toMap()
    val busy = on && open.any { LiveTranslator.isTranslating(it) }
    val held = if (on) open else emptyList()
    var retry by remember { mutableStateOf(0) }
    DisposableEffect(held, retry, LiveTranslator.source, LiveTranslator.target) {
        LiveTranslator.want(held)
        onDispose { LiveTranslator.release(held) }
    }
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        original()
        if (on && got.isNotEmpty()) {
            LiveFadeIn(true) {
                Row(Modifier.height(IntrinsicSize.Min)) {
                    Box(Modifier.width(2.dp).fillMaxHeight().background(me.yetone.alma.design.Sys.secondaryLabel.copy(alpha = 0.25f), RoundedCornerShape(1.dp)))
                    Box(Modifier.padding(start = 10.dp)) { render(LiveCompose.joined(blocks, got), true) }
                }
            }
        }
        if (open.isNotEmpty()) {
            val shown = on && got.isNotEmpty()
            val label = me.yetone.alma.support.L10n.tr(if (shown) "Hide translation" else "Translate")
            Box(
                Modifier
                    .offset(x = (-7).dp)
                    .size(width = 32.dp, height = 26.dp)
                    .clickable(
                        interactionSource = remember { androidx.compose.foundation.interaction.MutableInteractionSource() },
                        indication = null,
                        onClickLabel = label,
                    ) {
                        when {
                            busy -> {}
                            shown && got.size == open.size -> LiveTranslator.unask(open)
                            else -> { LiveTranslator.ask(open); if (on) retry++ }
                        }
                    }
                    .semantics { contentDescription = label },
                contentAlignment = Alignment.Center,
            ) {
                if (busy) me.yetone.alma.design.Spinner(12.dp)
                else me.yetone.alma.design.Sym("globe", 14.dp, if (shown) me.yetone.alma.design.Sys.label else me.yetone.alma.design.Sys.secondaryLabel)
            }
        }
    }
}

/** A translation coming in: opacity only, no movement. */
@Composable
private fun LiveFadeIn(fade: Boolean, content: @Composable () -> Unit) {
    val alpha = remember { Animatable(if (fade) 0f else 1f) }
    LaunchedEffect(Unit) { alpha.animateTo(1f, tween(220, easing = Motion.enter)) }
    Box(Modifier.graphicsLayer { this.alpha = alpha.value }) { content() }
}

/** The original's opacity while it is being translated: dimmed, still easy to read. */
private const val TRANSLATING_REST = 0.55f

/** Puts translations into a reply's prose. */
object LiveCompose {
    /** How long a reply's text stands still before its last block counts as done. */
    const val SETTLE_MS = 1200L

    /** The text with each translated block put where it stood. */
    fun replacing(text: String, blocks: List<LiveBlock>, got: Map<String, String>): String {
        val lines = text.split("\n").toMutableList()
        for (b in blocks.asReversed()) {
            val t = got[b.text] ?: continue
            if (b.end >= lines.size) continue
            for (i in b.end downTo b.start) lines.removeAt(i)
            lines.add(b.start, t)
        }
        return lines.joinToString("\n")
    }

    /** The translations alone, in order (list items stay one list). */
    fun joined(blocks: List<LiveBlock>, got: Map<String, String>): String {
        val out = StringBuilder()
        var prevItem = false
        for (b in blocks) {
            val t = got[b.text] ?: continue
            val item = b.text.firstOrNull()?.let { it in "-*+0123456789" } ?: false
            if (out.isNotEmpty()) out.append(if (item && prevItem) "\n" else "\n\n")
            out.append(t)
            prevItem = item
        }
        return out.toString()
    }
}
