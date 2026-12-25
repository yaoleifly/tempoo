// A conversation's leads (docs/lead.md): what GET /api/lead/links says about
// it, read every two seconds while it is on screen, and how the strip, the
// panel and the banners read that. The views are in LeadViews.kt.

package me.yetone.alma.lead

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.isActive
import kotlinx.coroutines.withTimeoutOrNull
import me.yetone.alma.networking.LeadApi
import me.yetone.alma.networking.LeadAsk
import me.yetone.alma.networking.LeadChild
import me.yetone.alma.networking.LeadLinkRef
import me.yetone.alma.networking.LeadLinks
import me.yetone.alma.networking.LeadLinksReply
import me.yetone.alma.networking.LeadOpen
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.L10n
import java.util.Locale
import me.yetone.alma.support.sharedStateOf

/** The links of one conversation ([ref]: `alma:<id>` or `herdr:<pane>`), as
 *  the computer it is on tells them. */
class LeadLinksModel(val ref: String) {
    var links by mutableStateOf<LeadLinks?>(null); private set
    var error by mutableStateOf<String?>(null)
    var busy by mutableStateOf(false); private set
    private val kick = Channel<Unit>(Channel.CONFLATED)
    /** The computer's Alma can't open a thread here (it is from before
     *  that): a card goes to its chat, as it did. */
    var noDetail by mutableStateOf(false); private set

    fun apply(l: LeadLinks) { links = l }

    fun refresh() { kick.trySend(Unit) }

    fun detailUnsupported() { noDetail = true }

    /** The conversation leading the threads on screen. */
    val leadRef: String get() = links?.lead?.ref ?: ref

    /** A thread's row as another read gave it, before the next poll. */
    fun take(child: LeadChild) {
        val l = links?.with(child)
        if (l != links) links = l
    }

    /** The ask just answered here: hidden while the thread still reads as
     *  asking it. After [answeredHold] ms the answer didn't take, and it shows. */
    private var answeredAsk by mutableStateOf<String?>(null)
    private var answeredUntil = 0L
    internal var answeredHold = 4_000L

    /** What [child] asks now. */
    fun ask(child: LeadChild): LeadAsk? = child.ask?.takeIf { child.state == "needs_you" && it.id != answeredAsk }

    fun answered(ask: LeadAsk, child: LeadChild) {
        answeredAsk = ask.id
        answeredUntil = clock() + answeredHold
        take(child)
        refresh()
    }

    private fun clock() = System.nanoTime() / 1_000_000

    /** Every two seconds while there is a computer that answers (less often
     *  while nothing changes, up to every eight); every ten when it doesn't,
     *  or its Alma has no leads yet (404). */
    suspend fun run(api: LeadApi) {
        noDetail = false
        var etag = ""
        val backoff = me.yetone.alma.support.PollBackoff(2_000, 8_000)
        while (currentCoroutineContext().isActive) {
            var wait = 2_000L
            try {
                when (val reply = api.links(ref, etag)) {
                    null -> { wait = 10_000; etag = "" }
                    LeadLinksReply.Unchanged -> { if (links == null) etag = ""; wait = backoff.next(false) }
                    is LeadLinksReply.Full -> { etag = reply.links.etag; apply(reply.links); wait = backoff.next(true) }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Throwable) {
                wait = 10_000
            }
            if (answeredAsk != null) {
                val left = answeredUntil - clock()
                if (left <= 0) answeredAsk = null else wait = minOf(wait, left)
            }
            if (withTimeoutOrNull(wait) { kick.receive() } != null) { etag = ""; backoff.reset() }
        }
    }

    /** An action on the computer, then a fresh read. */
    suspend fun call(block: suspend () -> Unit) {
        busy = true
        error = null
        try {
            block()
        } catch (e: CancellationException) {
            throw e
        } catch (e: me.yetone.alma.networking.ApiError) {
            // An Alma from before Lead: "Route not found" says nothing.
            error = if (e.status == 404) LeadL.unsupported else ErrorText.of(e, e.message ?: e.toString())
        } catch (e: Throwable) {
            error = ErrorText.of(e, e.message ?: e.toString())
        }
        busy = false
        refresh()
    }
}

/** How a thread's state reads: what its dot and label wear. */
enum class LeadTone { NeedsYou, Working, Starting, Review, Done, Merging, Settled, Quiet, Gone }

/** Where a card or banner goes: a chat id for `AppModel.open` (an Alma
 *  thread id, or `herdr:<pane>`) and the computer it is on (a pairing's
 *  pushKey; null for the one on screen). */
data class LeadTarget(val id: String, val mac: String?)

object Lead {
    fun tone(state: String): LeadTone = when (state) {
        "needs_you" -> LeadTone.NeedsYou
        "working" -> LeadTone.Working
        "starting" -> LeadTone.Starting
        "done" -> LeadTone.Done
        "review" -> LeadTone.Review
        "merging" -> LeadTone.Merging
        "settled" -> LeadTone.Settled
        "stopped", "missing" -> LeadTone.Gone
        else -> LeadTone.Quiet // idle, error
    }

    fun needsYou(children: List<LeadChild>) = children.count { !it.archived && it.stands == "needs_you" }

    /** What follows the strip's count: the threads that wait on the person,
     *  else, with nothing at work, the ones in review. */
    data class Waits(val words: String, val onPerson: Boolean)

    fun waits(children: List<LeadChild>): Waits? {
        val shown = children.filter { !it.archived }
        val n = needsYou(shown)
        if (n > 0) return Waits(LeadL.needsYouCount(n), onPerson = true)
        val review = shown.count { it.stands == "review" }
        if (review == 0 || shown.any { it.stands == "working" || it.stands == "starting" }) return null
        return Waits(LeadL.reviewCount(review), onPerson = false)
    }

    /** Whether a chat shows the strip: a lead with a thread not archived,
     *  or in Lead mode (switched from a menu, something must show it took). */
    fun showsStrip(l: LeadLinks?) = l != null && (l.shown.isNotEmpty() || l.lead?.active == true)

    /** `3 threads · 1 needs you`. */
    fun counts(children: List<LeadChild>): String {
        val shown = children.filter { !it.archived }
        return listOfNotNull(LeadL.threads(shown.size), waits(shown)?.words).joinToString(" · ")
    }

    /** `Claude Code · Mac mini · Working · 3m`; the computer only when it
     *  isn't the one the lead is on. */
    fun meta(c: LeadChild, now: Long = System.currentTimeMillis()): String = buildList {
        add(LeadL.agent(c.agent))
        c.computer?.label?.takeIf { it.isNotBlank() }?.let { add(it) }
        add(LeadL.state(c.stands))
        if (c.updatedAt > 0) add(ago(c.updatedAt, now))
    }.joinToString(" · ")

    /** `3m`, `2h`, `4d`: the age of the last change, short as on a card. */
    fun ago(at: Long, now: Long = System.currentTimeMillis()): String {
        val s = ((now - at) / 1000).coerceAtLeast(0)
        return when {
            s < 60 -> LeadL.now
            s < 3600 -> "${s / 60}m"
            s < 86_400 -> "${s / 3600}h"
            else -> "${s / 86_400}d"
        }
    }

    /** One muted line per link at the top of the conversation, in the
     *  contract's order: led by, continued from, continued in. */
    sealed class Banner(val text: String, val open: LeadOpen) {
        class LedBy(title: String, open: LeadOpen) : Banner(LeadL.ledBy(title), open)
        class From(title: String, open: LeadOpen) : Banner(LeadL.continuedFrom(title), open)
        class To(r: LeadLinkRef) : Banner(LeadL.continuedIn(titleOf(r.title), LeadL.agent(r.agent), r.computer?.label), r.open)
    }

    fun banners(l: LeadLinks?): List<Banner> {
        l ?: return emptyList()
        return buildList {
            l.ledBy?.let { add(Banner.LedBy(titleOf(it.title), it.open)) }
            l.handoffFrom?.let { add(Banner.From(titleOf(it.title), it.open)) }
            l.handoffTo.forEach { add(Banner.To(it)) }
        }
    }

    fun titleOf(t: String) = t.trim().ifEmpty { LeadL.untitled }

    /** Where [open] goes from a chat served by the computer [served] (its
     *  pushKey; null when that pairing has none): `open.computer` is a
     *  computer as the server knows it, and null is the server itself.
     *  Null when it is on a computer this phone isn't paired with
     *  ([known]: the pairings' pushKeys) or names nothing to open. */
    fun target(open: LeadOpen, served: String?, known: Set<String>): LeadTarget? {
        val id = open.threadId?.takeIf { it.isNotEmpty() }
            ?: open.pane?.takeIf { it.isNotEmpty() }?.let { "herdr:$it" }
            ?: return null
        val mac = open.computer?.id ?: served
        if (open.computer != null && mac !in known) return null
        return LeadTarget(id, mac)
    }

    /** Agents a conversation can be handed to, in the contract's order. */
    val agents = listOf("alma", "claude", "codex", "pi", "omp", "amp", "opencode", "devin", "hermes", "agy", "grok")

    /** Coding agents take a folder; Alma takes the source's project. */
    fun takesFolder(agent: String) = agent != "alma"
}

/** How a lead's threads are ordered in the strip and panel (Discord: CHENTUOYAN). */
enum class LeadThreadSort(val raw: String) {
    /** Needs you first, then active (working / starting), then errors, then
     *  what waits for review, then finished, then what is on its way in or
     *  settled; newest created first within each group. */
    Running("running"),
    /** Newest created first (descending `#n`). */
    Newest("newest"),
    /** Oldest created first (ascending `#n`, original chronological order). */
    Oldest("oldest"),
    /** Most recently active first (descending `updatedAt`). */
    Recent("recent");

    val title: String
        get() = when (this) {
            Running -> LeadL.sortRunning
            Newest -> LeadL.sortNewest
            Oldest -> LeadL.sortOldest
            Recent -> LeadL.sortRecent
        }

    val symbol: String
        get() = when (this) {
            Running -> "waveform.path.ecg"
            Newest -> "arrow.down"
            Oldest -> "arrow.up"
            Recent -> "clock"
        }

    /** Orders [children] by this mode with deterministic tie-breaking. */
    fun sort(children: List<LeadChild>): List<LeadChild> =
        children.sortedWith(comparator(this))

    companion object {
        const val DEFAULTS_KEY = "lead.threadSort"
        val Default: LeadThreadSort = Running

        fun of(raw: String?): LeadThreadSort = entries.firstOrNull { it.raw == raw } ?: Default

        /** Lower sorts first in [Running] mode: what needs the person, then
         *  active threads, then errors, then what waits for review, then
         *  finished / idle; what is on its way in or settled goes last. */
        fun statusRank(state: String): Int = when (state) {
            "needs_you" -> 0
            "working", "starting" -> 1
            "error" -> 2
            "review" -> 3
            "merging" -> 5
            "settled" -> 6
            else -> 4
        }

        fun comparator(mode: LeadThreadSort): Comparator<LeadChild> = Comparator { a, b ->
            when (mode) {
                Running -> {
                    val r = statusRank(a.stands).compareTo(statusRank(b.stands))
                    if (r != 0) r
                    else b.n.compareTo(a.n).takeIf { it != 0 }
                        ?: b.updatedAt.compareTo(a.updatedAt).takeIf { it != 0 }
                        ?: a.ref.compareTo(b.ref)
                }
                Newest -> b.n.compareTo(a.n).takeIf { it != 0 }
                    ?: b.updatedAt.compareTo(a.updatedAt).takeIf { it != 0 }
                    ?: a.ref.compareTo(b.ref)
                Oldest -> a.n.compareTo(b.n).takeIf { it != 0 }
                    ?: a.updatedAt.compareTo(b.updatedAt).takeIf { it != 0 }
                    ?: a.ref.compareTo(b.ref)
                Recent -> b.updatedAt.compareTo(a.updatedAt).takeIf { it != 0 }
                    ?: b.n.compareTo(a.n).takeIf { it != 0 }
                    ?: a.ref.compareTo(b.ref)
            }
        }
    }
}

fun LeadLinks.shown(sort: LeadThreadSort): List<LeadChild> = sort.sort(shown)
fun LeadLinks.archived(sort: LeadThreadSort): List<LeadChild> = sort.sort(archived)

/** Stored Lead UI preferences, observed by [LeadStrip] and [LeadPanel]. */
object LeadPrefs {
    internal var reader: (String) -> String? = { k -> runCatching { Defaults.string(k) }.getOrNull() }
    internal var writer: (String, String?) -> Unit = { k, v -> runCatching { Defaults.set(k, v) } }

    var sort by sharedStateOf(LeadThreadSort.of(reader(LeadThreadSort.DEFAULTS_KEY)))
        private set

    fun updateSort(mode: LeadThreadSort) {
        sort = mode
        writer(LeadThreadSort.DEFAULTS_KEY, mode.raw)
    }

    internal fun reload() {
        sort = LeadThreadSort.of(reader(LeadThreadSort.DEFAULTS_KEY))
    }
}

// ---- Words (en, zh, ja) ----

object LeadL {
    private val lang: Int get() = when {
        L10n.chinese -> 1
        L10n.choice == L10n.SYSTEM && Locale.getDefault().language == "ja" -> 2
        else -> 0
    }
    private fun p(en: String, zh: String, ja: String) = when (lang) { 1 -> zh; 2 -> ja; else -> en }

    val lead get() = p("Lead", "Lead", "リード")
    val untitled get() = p("Untitled", "未命名", "無題")
    val open get() = p("Open", "打开", "開く")
    val openLead get() = p("Open the lead", "打开 Lead", "リードを開く")
    val archive get() = p("Archive", "归档", "アーカイブ")
    val unarchive get() = p("Unarchive", "取消归档", "アーカイブ解除")
    fun archived(n: Int) = p("Archived ($n)", "已归档（$n）", "アーカイブ済み（$n）")
    val goal get() = p("Goal", "目标", "ゴール")
    val save get() = p("Save", "保存", "保存")
    val leadMode get() = p("Lead mode", "Lead 模式", "リードモード")
    val threadsHeader get() = p("Threads", "线程", "スレッド")
    val sort get() = p("Sort", "排序", "並び替え")
    val sortRunning get() = p("Running First", "运行中优先", "実行中を先に")
    val sortNewest get() = p("Newest First", "最新创建", "新しい順")
    val sortOldest get() = p("Oldest First", "最早创建", "古い順")
    val sortRecent get() = p("Recently Active", "最近活跃", "最近の更新順")
    val failed get() = p("Couldn't change the lead", "没能修改 Lead", "リードを変更できませんでした")
    val unsupported get() = p(
        "The Alma on this computer doesn't have Lead yet. Update it, then try again.",
        "这台电脑上的 Alma 还没有 Lead。更新 Alma 后再试。",
        "このコンピュータの Alma にはまだ Lead がありません。アップデートしてからもう一度お試しください。",
    )
    val newLead get() = p("New lead", "新建 Lead", "新しいリード")
    val handOff get() = p("Hand off…", "交接…", "引き継ぐ…")
    val handOffAction get() = p("Hand off", "交接", "引き継ぐ")
    val cancel get() = p("Cancel", "取消", "キャンセル")
    val agentHeader get() = p("Agent", "Agent", "エージェント")
    val computerHeader get() = p("Computer", "电脑", "コンピューター")
    val thisComputer get() = p("This computer", "这台电脑", "このコンピューター")
    val folder get() = p("Folder", "文件夹", "フォルダー")
    val note get() = p("Note", "备注", "メモ")
    val notePlaceholder get() = p("What should it pick up?", "接手后要做什么？", "何を引き継ぎますか？")
    val advanced get() = p("Advanced", "高级", "詳細")
    val noAgents get() = p("No agents are installed on this computer.", "这台电脑上没有装好的 Agent。", "このコンピューターにはエージェントがありません。")
    val unreachable get() = p("That computer isn't paired with this phone.", "这台手机没有配对那台电脑。", "このスマートフォンはそのコンピューターとペアリングされていません。")
    val placeholder get() = p(
        "Describe the goal — the lead splits it into threads",
        "描述目标——Lead 会把它拆成几条线程",
        "ゴールを書いてください — リードがスレッドに分けます",
    )
    val now get() = p("now", "刚刚", "今")
    val back get() = p("Back", "返回", "戻る")
    val allow get() = p("Allow", "允许", "許可")
    val allowInChat get() = p("Allow in Chat", "本对话允许", "このチャットで許可")
    val deny get() = p("Deny", "拒绝", "拒否")
    val submit get() = p("Submit", "提交", "送信")
    val typeSomething get() = p("Type something", "输入内容", "入力してください")
    val recommended get() = p("Recommended", "推荐", "おすすめ")
    val askChanged get() = p("The question has changed. Nothing was sent.", "问题已经变了，没有发送任何内容。", "質問が変わりました。何も送信していません。")
    fun notSent(why: String) = p("Not sent: $why", "未发送：$why", "送信できませんでした：$why")

    fun threads(n: Int) = p(if (n == 1) "1 thread" else "$n threads", "$n 条线程", "スレッド $n")
    fun needsYouCount(n: Int) = p("$n needs you", "$n 条等你", "$n 件あなた待ち")
    fun reviewCount(n: Int) = p("$n in review", "$n 条待审", "$n 件レビュー待ち")
    /** A pull request whose CI the thread couldn't get to pass. */
    val ciFailed get() = p("CI still fails", "CI 仍未通过", "CI がまだ失敗しています")
    fun ledBy(t: String) = p("Led by $t", "由「$t」带领", "$t がリード")
    fun continuedFrom(t: String) = p("Continued from $t", "接续自「$t」", "$t から引き継ぎ")
    fun continuedIn(t: String, agent: String, computer: String?) =
        if (computer.isNullOrBlank()) p("Continued in $t · $agent", "已在「$t」继续 · $agent", "$t で続行 · $agent")
        else p("Continued in $t · $agent on $computer", "已在「$t」继续 · $computer 上的 $agent", "$t で続行 · $computer の $agent")

    fun agent(id: String) = when (id) {
        "alma" -> "Alma"
        "claude" -> "Claude Code"
        "codex" -> "Codex"
        "pi" -> "pi"
        "omp" -> "omp"
        "amp" -> "Amp"
        "opencode" -> "OpenCode"
        "devin" -> "Devin"
        "hermes" -> "Hermes"
        "agy" -> "Antigravity"
        "grok" -> "Grok Build"
        else -> id
    }

    fun state(s: String) = when (s) {
        "starting" -> p("Starting", "启动中", "起動中")
        "working" -> p("Working", "进行中", "作業中")
        "needs_you" -> p("Needs you", "等你回复", "あなた待ち")
        "done" -> p("Done", "已完成", "完了")
        "idle" -> p("Idle", "空闲", "待機中")
        "error" -> p("Error", "出错", "エラー")
        "stopped" -> p("Stopped", "已停止", "停止")
        "missing" -> p("Gone", "已关闭", "終了")
        "review" -> p("In review", "待审", "レビュー待ち")
        "merging" -> p("Merging", "合并中", "マージ中")
        "settled" -> p("Settled", "已了结", "決着済み")
        else -> s
    }
}
