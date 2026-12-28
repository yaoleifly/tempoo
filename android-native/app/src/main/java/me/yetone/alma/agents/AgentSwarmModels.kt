// The swarm a herdr chat belongs to (electron/swarm, docs/swarm.md): what
// GET /api/herdr/swarm?pane= says, read every two seconds while the chat is
// on screen, and how the Swarm panel reads it. Port of the desktop's
// desktop-native/internal/app/hdc_swarm.go; the views are AgentSwarmView.kt
// and AgentSwarmGraph.kt.

package me.yetone.alma.agents

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.isActive
import kotlinx.coroutines.withTimeoutOrNull
import me.yetone.alma.networking.Backend
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Iso
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import java.time.Instant
import java.util.Locale

// ---- What the server says (SwarmService.snapshot) ----

data class SwarmDone(val seq: Int, val at: Instant?, val summary: String)

data class SwarmInfo(
    val id: String,
    val title: String,
    val createdAt: Instant?,
    val done: SwarmDone?,
    val counts: Map<String, Int>,
    val stalls: Int,
    /** The seqs of the posts still waiting for the person's answer; null from a server older than the list. */
    val asks: List<Int>? = null,
) {
    fun count(k: String) = counts[k] ?: 0
}

data class SwarmMember(
    val name: String,
    val role: String,
    val pane: String?,
    val agent: String?,
    val model: String?,
    val parent: String?,
    val group: String?,
    val state: String,
    val done: Boolean,
    val posts: Int,
    val activity: String?,
    val unread: Int,
    val brief: String?,
) {
    val isCoordinator: Boolean get() = role == Swarm.COORD
    val killed: Boolean get() = state == "killed"
}

data class SwarmPost(
    val seq: Int,
    val agent: String,
    val text: String,
    val time: Instant?,
    val channel: String?,
    val to: List<String>,
    val all: Boolean,
    val kind: String?,
    val refs: List<Int>,
) {
    fun names(name: String) = name in to
    val channelName: String get() = channel?.takeIf { it.isNotEmpty() } ?: "main"
}

data class SwarmEdge(val from: String, val to: String, val count: Int, val last: Int)

data class SwarmChannel(val name: String, val archived: Boolean)

data class SwarmThread(val id: String, val title: String, val goal: String, val tasks: List<String>)

data class SwarmPlan(val goalTitle: String?, val goalLine: String?, val tasks: Map<String, String>, val threads: List<SwarmThread>)

data class SwarmSnap(
    val etag: String,
    val me: String?,
    val swarm: SwarmInfo,
    val members: List<SwarmMember>,
    val posts: List<SwarmPost>,
    val total: Int,
    val edges: List<SwarmEdge>,
    val channels: List<SwarmChannel>,
    val plan: SwarmPlan?,
) {
    fun member(name: String?): SwarmMember? = name?.let { n -> members.firstOrNull { it.name == n } }

    /** The members that do the work, in the order they joined. */
    val workers: List<SwarmMember> get() = members.filter { !it.isCoordinator && !it.killed }

    val doneWorkers: Int get() = workers.count { it.done }

    /**
     * How many posts wait for the person's answer. A server older than `asks` can't say which were
     * answered: there every post naming the person since they last posted counts.
     */
    val mentions: Int get() {
        swarm.asks?.let { return it.size }
        var n = 0
        for (p in posts.asReversed()) {
            if (p.agent == Swarm.YOU) break
            if (p.names(Swarm.YOU)) n++
        }
        return n
    }

    /** How many members wait on a question in their chats. */
    val blocked: Int get() = members.count { it.state == "blocked" }

    val title: String get() = swarm.title.ifEmpty { plan?.goalTitle?.takeIf { it.isNotEmpty() } ?: SwarmL.untitled }
}

/** One answer of GET /api/herdr/swarm. */
sealed class SwarmReply {
    data object None : SwarmReply()
    data object Unchanged : SwarmReply()
    data class Full(val snap: SwarmSnap) : SwarmReply()
}

object Swarm {
    const val YOU = "you"
    const val MONITOR = "monitor"
    const val COORD = "coordinator"

    private fun JsonValue?.str(): String? = this?.string?.takeIf { it.isNotEmpty() }
    private fun JsonValue?.num(): Int = this?.int ?: 0
    private fun JsonValue?.strings(): List<String> = this?.array?.mapNotNull { it.string } ?: emptyList()

    /** Reads an answer leniently, every field optional; null when it isn't one. */
    fun decode(j: JsonValue?): SwarmReply? {
        if (j?.obj == null) return null
        if (j["unchanged"]?.bool == true) return SwarmReply.Unchanged
        val s = j["swarm"]
        if (s == null || s.isNull || s.obj == null) return SwarmReply.None
        val done = s["done"]?.takeIf { it.obj != null }?.let { SwarmDone(it["seq"].num(), Iso.parse(it["at"].str()), it["summary"].str() ?: "") }
        val info = SwarmInfo(
            id = s["id"].str() ?: "",
            title = s["title"].str() ?: "",
            createdAt = Iso.parse(s["createdAt"].str()),
            done = done,
            counts = s["counts"]?.obj?.mapValues { it.value.int ?: 0 } ?: emptyMap(),
            stalls = s["stalls"].num(),
            asks = s["asks"]?.array?.mapNotNull { it.int },
        )
        val members = (j["members"]?.array ?: emptyList()).mapNotNull { m ->
            val name = m["name"].str() ?: return@mapNotNull null
            SwarmMember(
                name = name,
                role = m["role"].str() ?: "worker",
                pane = m["pane"].str(),
                agent = m["agent"].str(),
                model = m["model"].str(),
                parent = m["parent"].str(),
                group = m["group"].str(),
                state = m["state"].str() ?: "waiting",
                done = m["done"]?.bool ?: false,
                posts = m["posts"].num(),
                activity = m["activity"].str(),
                unread = m["unread"].num(),
                brief = m["brief"].str(),
            )
        }
        val posts = (j["posts"]?.array ?: emptyList()).mapNotNull { p ->
            val seq = p["seq"]?.int ?: return@mapNotNull null
            SwarmPost(
                seq = seq,
                agent = p["agent"].str() ?: "",
                text = p["text"]?.string ?: "",
                time = Iso.parse(p["time"].str()),
                channel = p["channel"].str(),
                to = p["to"].strings(),
                all = p["all"]?.bool ?: false,
                kind = p["kind"].str(),
                refs = p["refs"]?.array?.mapNotNull { it.int } ?: emptyList(),
            )
        }
        val edges = (j["edges"]?.array ?: emptyList()).mapNotNull { e ->
            val from = e["from"].str() ?: return@mapNotNull null
            val to = e["to"].str() ?: return@mapNotNull null
            SwarmEdge(from, to, e["count"].num(), e["last"].num())
        }
        val channels = (j["channels"]?.array ?: emptyList()).mapNotNull { c ->
            c.string?.let { SwarmChannel(it, false) } ?: c["name"].str()?.let { SwarmChannel(it, c["archived"]?.bool ?: false) }
        }
        val plan = j["plan"]?.takeIf { it.obj != null }?.let { p ->
            SwarmPlan(
                goalTitle = p["goal"]?.get("title").str(),
                goalLine = p["goal"]?.get("line").str(),
                tasks = p["tasks"]?.obj?.mapNotNull { (k, v) -> v.string?.let { k to it } }?.toMap() ?: emptyMap(),
                threads = (p["threads"]?.array ?: emptyList()).map { t ->
                    SwarmThread(t["id"].str() ?: "", t["title"].str() ?: "", t["goal"].str() ?: "", t["tasks"].strings())
                },
            )
        }
        return SwarmReply.Full(
            SwarmSnap(
                etag = j["etag"].str() ?: "",
                me = j["me"].str(),
                swarm = info,
                members = members,
                posts = posts.sortedBy { it.seq },
                total = j["total"]?.int ?: posts.size,
                edges = edges,
                channels = channels,
                plan = plan,
            )
        )
    }

    /** The members as the Members tab lists them: the coordinator, then each
     *  worker followed by its own helpers; the killed last. */
    fun tree(s: SwarmSnap): List<Pair<SwarmMember, Int>> {
        val out = ArrayList<Pair<SwarmMember, Int>>()
        val placed = HashSet<String>()
        val kids = LinkedHashMap<String, MutableList<SwarmMember>>()
        val roots = ArrayList<SwarmMember>()
        val killed = ArrayList<SwarmMember>()
        for (m in s.members) when {
            m.killed -> killed += m
            m.isCoordinator || m.parent == null || s.member(m.parent) == null -> roots += m
            else -> kids.getOrPut(m.parent) { ArrayList() } += m
        }
        fun walk(m: SwarmMember, d: Int) {
            if (!placed.add(m.name)) return
            out += m to d
            // The coordinator's own are the workers, in line with it.
            kids[m.name]?.forEach { walk(it, if (m.isCoordinator) 0 else d + 1) }
        }
        for (m in roots.sortedBy { if (it.isCoordinator) 0 else 1 }) walk(m, 0)
        // A helper whose parent was killed, or a loop: still listed.
        for (m in s.members) if (!m.killed && m.name !in placed) { placed += m.name; out += m to 0 }
        killed.forEach { out += it to 0 }
        return out
    }

    data class Section(val id: String, val title: String, val goal: String, val members: List<SwarmMember>)

    /** The plan's threads with their members, then any worker no thread
     *  names; with no plan, one section of every worker. */
    fun sections(s: SwarmSnap): List<Section> {
        val out = ArrayList<Section>()
        val placed = HashSet<String>()
        s.plan?.threads?.forEachIndexed { i, t ->
            val ms = ArrayList<SwarmMember>()
            for (raw in t.tasks) {
                val name = raw.removePrefix("@").lowercase()
                s.member(name)?.let { if (placed.add(it.name)) ms += it }
                // A thread naming a group takes its members.
                for (m in s.members) if (m.group == name && placed.add(m.name)) ms += m
            }
            val id = t.id.ifEmpty { "$i" }
            if (ms.isNotEmpty()) out += Section(id, t.title.ifEmpty { id }, t.goal, ms)
        }
        val rest = s.members.filter { !it.isCoordinator && !it.killed && it.name !in placed }
        if (rest.isNotEmpty()) out += Section("rest", if (out.isEmpty()) SwarmL.tasks else SwarmL.other, "", rest)
        return out
    }

    /** Where a worker stands, in the order the progress bar lists them. */
    val standings = listOf("done", "working", "blocked", "waiting", "stopped")

    fun standing(m: SwarmMember): String = when {
        m.done -> "done"
        m.state == "starting" -> "working"
        m.state in standings -> m.state
        else -> "waiting"
    }

    /** Whether a post goes under the one before it, without its author again:
     *  the same one's, of the same kind (talk, or a round of briefs), within
     *  two minutes. */
    fun grouped(prev: SwarmPost, post: SwarmPost): Boolean =
        prev.agent == post.agent && prev.channelName == post.channelName && prev.kind == post.kind &&
            (post.kind.isNullOrEmpty() || post.kind == "brief") && prev.time != null && post.time != null &&
            java.time.Duration.between(prev.time, post.time).seconds < 120

    /** How many lines a long post shows until it is opened. */
    const val CLAMP = 6

    /** Whether a post is long: a few lines past the clamp, so More always has
     *  more than a line or two to show. A wide character takes two columns. */
    fun isLong(text: String, width: Float, font: Float): Boolean {
        val per = maxOf(16, ((if (width > 0) width else 300f) / (font * 0.5f)).toInt())
        var lines = 0
        for (line in text.lineSequence()) {
            var cols = 0
            for (c in line) cols += if (c.code >= 0x1100) 2 else 1
            lines += maxOf(1, (cols + per - 1) / per)
            if (lines > CLAMP + 3) return true
        }
        return false
    }

    private val token = Regex("""@#?[a-z0-9][a-z0-9_-]*|#\d+\b|\[done]|\[stall]""", RegexOption.IGNORE_CASE)

    enum class Tok { Text, Mention, You, Ref }

    /** A post's text in runs: mentions, the person's own, refs; [done] and
     *  [stall] dropped (the post's badge says them). */
    fun runs(text: String): List<Pair<Tok, String>> {
        val out = ArrayList<Pair<Tok, String>>()
        var at = 0
        for (m in token.findAll(text)) {
            if (m.range.first < at) continue
            if (m.range.first > at) out += Tok.Text to text.substring(at, m.range.first)
            val tok = m.value
            val low = tok.lowercase()
            var end = m.range.last + 1
            when {
                low == "[done]" || low == "[stall]" -> if (end < text.length && text[end] == ' ') end++
                low == "@you" -> out += Tok.You to tok
                low.startsWith("@") -> out += Tok.Mention to tok
                else -> out += Tok.Ref to tok
            }
            at = end
        }
        if (at < text.length) out += Tok.Text to text.substring(at)
        return out
    }

    fun initial(name: String): String = name.firstOrNull()?.uppercaseChar()?.toString() ?: "?"
}

// ---- The panel's state, and the poll ----

class AgentSwarmModel(val paneID: String) {
    var snap by mutableStateOf<SwarmSnap?>(null); private set
    var tab by mutableStateOf("overview")
    var channel by mutableStateOf("")
    var draft by mutableStateOf("")
    var sending by mutableStateOf(false); private set
    var error by mutableStateOf<String?>(null)
    /** The member (or "end") a first tap on kill readied. */
    var armed by mutableStateOf<String?>(null)
    /** The graph replaying the board since then (ms); 0 when it isn't. */
    var replayFrom by mutableLongStateOf(0L)
    /** Bumped to send the board to its end at once (opening it, posting). */
    var jump by mutableStateOf(0)
    /** Posts that came in after the panel first read the swarm, and when (ms). */
    val arrived = mutableStateMapOf<Int, Long>()
    private var seen = 0
    private val kick = Channel<Unit>(Channel.CONFLATED)

    /** Takes a snapshot in: posts newer than the last seen are "arrived",
     *  for the board's rise and the graph's travelling dots. */
    fun apply(s: SwarmSnap, now: Long = System.currentTimeMillis()) {
        arrived.keys.filter { now - (arrived[it] ?: 0) > 3_000 }.forEach { arrived.remove(it) }
        val first = snap?.swarm?.id != s.swarm.id
        val top = s.posts.maxOfOrNull { it.seq } ?: 0
        if (!first) for (p in s.posts) if (p.seq > seen) arrived[p.seq] = now
        if (first) { seen = 0; jump++ }
        seen = maxOf(seen, top)
        if (s.members.none { it.name == armed } && armed != "end") armed = null
        snap = s
    }

    fun clear() { snap = null }

    fun refresh() { kick.trySend(Unit) }

    /** Follows the chat's swarm: every two seconds while there is one, every
     *  five while there is none (a /swarm may start one any time), every
     *  ten when the computer doesn't answer or its Alma has no swarms. A
     *  swarm that has gone quiet is read less often, up to every six. */
    suspend fun run(backend: Backend) {
        var etag = ""
        val backoff = me.yetone.alma.support.PollBackoff(2_000, 6_000)
        while (currentCoroutineContext().isActive) {
            var wait = 2_000L
            try {
                val path = "/api/herdr/swarm?pane=" + queryEncode(paneID) + (if (etag.isNotEmpty()) "&etag=" + queryEncode(etag) else "")
                val r = backend.get(path)
                when (val reply = if (r.isOK) Swarm.decode(r.json) else null) {
                    null -> wait = 10_000
                    SwarmReply.Unchanged -> { if (snap == null) etag = ""; wait = backoff.next(false) }
                    SwarmReply.None -> { etag = ""; wait = 5_000; snap = null }
                    is SwarmReply.Full -> { etag = reply.snap.etag; apply(reply.snap); wait = backoff.next(true) }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Throwable) {
                wait = 10_000
            }
            if (withTimeoutOrNull(wait) { kick.receive() } != null) { etag = ""; backoff.reset() }
        }
    }

    /** Posts an action as the person, then reads the swarm again. */
    suspend fun call(backend: Backend?, path: String, body: JsonValue) {
        if (backend == null) return
        sending = true
        error = null
        try {
            val r = backend.post(path, body)
            if (!r.isOK) error = r.json?.get("error")?.get("message")?.string ?: SwarmL.http(r.status)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            error = ErrorText.of(e, e.toString())
        }
        sending = false
        refresh()
    }

    fun postBody(text: String): JsonValue? {
        val s = snap ?: return null
        val pairs = mutableListOf<Pair<String, Any?>>("as" to Swarm.YOU, "id" to s.swarm.id, "text" to text)
        if (channel.isNotEmpty() && channel != "main") pairs += "channel" to channel
        return JsonValue.of(*pairs.toTypedArray())
    }
}

// ---- Words (en, zh, ja, ko: the desktop's herdr.swarm.* strings) ----

/** The panel's own words. Not L10n's English-keyed table: "Needs you",
 *  "Done" and "Board" already say other things there, and the swarm speaks
 *  Japanese too, as on the desktop. */
object SwarmL {
    private val lang: Int get() = when {
        L10n.chinese -> 1
        L10n.choice == L10n.SYSTEM && Locale.getDefault().language == "ja" -> 2
        L10n.korean -> 3
        else -> 0
    }
    private fun p(en: String, zh: String, ja: String, ko: String) = when (lang) { 1 -> L10n.zh(zh); 2 -> ja; 3 -> ko; else -> en }

    val open get() = p("Open the swarm", "打开 Swarm", "Swarm を開く", "Swarm 열기")
    val untitled get() = "Swarm"
    val done get() = p("Done", "已完成", "完了", "완료")
    fun working(n: Int) = p("$n working", "$n 个在干活", "$n 件作業中", "${n}개 작업 중")
    fun waiting(n: Int) = p("$n waiting", "$n 个在等", "$n 件待機中", "${n}개 대기 중")
    val needsYou get() = p("Needs you", "等你回复", "あなた待ち", "입력 필요")
    fun workers(n: Int) = p(if (n == 1) "1 worker" else "$n workers", "$n 个 worker", "ワーカー $n", "Worker ${n}개")
    fun posts(n: Int) = p(if (n == 1) "1 post" else "$n posts", "$n 条消息", "投稿 $n", "게시물 ${n}개")
    fun since(t: String) = p("since $t", "$t 开始", "$t から", "${t}부터")
    val finished get() = p("Finished", "已完成", "完了しました", "완료됨")
    val progress get() = p("Progress", "进度", "進捗", "진행 상황")
    fun ofDone(d: Int, t: Int) = p("$d of $t done", "$d/$t 完成", "$t 件中 $d 件完了", "${t}개 중 ${d}개 완료")
    val tasks get() = p("Tasks", "任务", "タスク", "작업")
    val other get() = p("Other", "其他", "その他", "기타")
    val end get() = p("End swarm", "结束 Swarm", "Swarm を終了", "Swarm 종료")
    val endConfirm get() = p("Tap again to end", "再点一次结束", "もう一度タップで終了", "종료하려면 다시 탭하세요")
    fun openChat(name: String) = p("Open $name's chat", "打开 $name 的对话", "$name のチャットを開く", "$name 채팅 열기")
    val allChannels get() = p("All", "全部", "すべて", "전체")
    val noPosts get() = p("Nothing on the board yet", "看板上还没有消息", "ボードにはまだ何もありません", "아직 보드에 게시물이 없어요")
    val older get() = p(
        "Earlier posts are on the computer: alma swarm read --since 0",
        "更早的消息在电脑上：alma swarm read --since 0",
        "それ以前の投稿はコンピューター上に：alma swarm read --since 0",
        "이전 게시물은 컴퓨터에서 볼 수 있어요: alma swarm read --since 0",
    )
    val you get() = p("You", "你", "あなた", "나")
    val more get() = p("More", "展开", "続き", "더 보기")
    val less get() = p("Show less", "收起", "閉じる", "간단히 보기")
    val placeholder get() = p("Post to the board — @name wakes them", "发到看板 — @名字 会叫醒对方", "ボードに投稿 — @名前 で呼び出し", "보드에 게시 — @이름을 쓰면 그 멤버를 깨워요")
    fun placeholderIn(ch: String) = p("Post to #$ch", "发到 #$ch", "#$ch に投稿", "#${ch}에 게시")
    val send get() = p("Post", "发送", "投稿", "게시")
    val coordinator get() = p("coordinator", "协调者", "コーディネーター", "Coordinator")
    fun kill(name: String) = p("Kill $name", "终止 $name", "$name を停止", "$name Kill")
    val killConfirm get() = p("Kill", "终止", "停止", "Kill")
    fun killAsk(name: String) = p("Kill $name?", "终止 $name？", "$name を停止しますか？", "$name 멤버를 kill할까요?")
    val killMessage get() = p("Its pane closes and it leaves the swarm.", "它的窗格会关闭，并离开这个 Swarm。", "ペインが閉じ、Swarm から外れます。", "멤버의 pane이 닫히고 swarm에서 빠져요.")
    val replay get() = p("Replay", "回放", "リプレイ", "다시 재생")
    val stopReplay get() = p("Stop", "停止", "停止", "중지")
    val noGraph get() = p("Mentions between members show up here", "成员之间的 @ 会显示在这里", "メンバー間のメンションがここに表示されます", "멤버끼리 주고받은 멘션이 여기에 표시돼요")
    fun http(status: Int) = p("The computer answered with HTTP $status.", "电脑返回了 HTTP $status。", "コンピューターが HTTP $status を返しました。", "컴퓨터가 HTTP $status 응답을 보냈어요.")

    fun state(s: String) = when (s) {
        "working" -> p("Working", "干活中", "作業中", "작업 중")
        "waiting" -> p("Waiting", "等待中", "待機中", "대기 중")
        "blocked" -> needsYou
        "starting" -> p("Starting", "启动中", "起動中", "시작 중")
        "stopped" -> p("Stopped", "已停下", "停止中", "중지됨")
        "killed" -> p("Killed", "已终止", "停止済み", "Kill됨")
        else -> s
    }

    fun tab(id: String) = when (id) {
        "board" -> p("Board", "看板", "ボード", "보드")
        "members" -> p("Members", "成员", "メンバー", "멤버")
        "graph" -> p("Graph", "关系图", "グラフ", "그래프")
        else -> p("Overview", "概览", "概要", "개요")
    }

    fun badge(kind: String?) = when (kind) {
        "done" -> p("Done", "完成", "完了", "완료")
        "brief" -> p("Brief", "任务说明", "ブリーフ", "작업 설명")
        "stall" -> p("Stalled", "卡住了", "停滞", "멈춰 있음")
        else -> null
    }
}

/** An Alma chat whose agents are herdr chats here (GET /api/lead/all): the
 *  commander of a legion, or a lead. It has no row in the agents list, so its
 *  agents go under one that names it, as on the desktop (Discord: jym). */
data class AgentAlmaLead(
    /** The Alma chat. */
    val id: String,
    val title: String,
    val panes: List<String>,
    /** The chat is on the computer this app has open, which can show it. */
    val here: Boolean = true,
) {
    /** One place in a section: a chat, or the chats of one lead, which stand
     *  together where the first of them did. */
    data class Placed(val lead: AgentAlmaLead?, val tabs: List<HerdrTab>)

    companion object {
        fun all(leads: JsonValue?): List<AgentAlmaLead> = leads?.array.orEmpty().mapNotNull { l ->
            val ref = l["ref"]?.string ?: return@mapNotNull null
            val id = ref.removePrefix("alma:").takeIf { it != ref && it.isNotEmpty() } ?: return@mapNotNull null
            val title = l["title"]?.string?.trim()?.takeIf { it.isNotEmpty() } ?: return@mapNotNull null
            val panes = l["children"]?.array.orEmpty().mapNotNull { AgentSwarmTeam.localPane(it.string) }
            if (panes.isEmpty()) null else AgentAlmaLead(id, title, panes)
        }.sortedBy { it.id }

        /** Each chat to the Alma chat it goes under. One already under another
         *  chat's row stays there, and a lead with a single chat gets no row. */
        fun over(snapshot: HerdrSnapshot, leads: List<AgentAlmaLead>, nest: Map<String, String>): Map<String, AgentAlmaLead> {
            val out = HashMap<String, AgentAlmaLead>()
            for (lead in leads) {
                val tabs = lead.panes.mapNotNull { snapshot.pane(it)?.tabID }.distinct()
                    .filter { snapshot.tab(it) != null && it !in nest && it !in out }
                if (tabs.size > 1) for (tab in tabs) out[tab] = lead
            }
            return out
        }

        fun placed(tabs: List<HerdrTab>, over: Map<String, AgentAlmaLead>): List<Placed> {
            if (over.isEmpty()) return tabs.map { Placed(null, listOf(it)) }
            val out = mutableListOf<Placed>()
            val at = HashMap<String, Int>()
            for (tab in tabs) {
                val lead = over[tab.id]
                val i = lead?.let { at[it.id] }
                if (i != null) {
                    out[i] = out[i].copy(tabs = out[i].tabs + tab)
                } else {
                    if (lead != null) at[lead.id] = out.size
                    out += Placed(lead, listOf(tab))
                }
            }
            return out
        }

        /** Which leads the person folded or opened by hand; the others go by
         *  the computer's setting. */
        fun decodeFolds(raw: String?): Map<String, Boolean> =
            raw.orEmpty().split("\n").filter { it.length > 1 }.associate { it.drop(1) to (it[0] == '+') }

        fun encodeFolds(folds: Map<String, Boolean>): String? =
            folds.map { (id, folded) -> (if (folded) "+" else "-") + id }.sorted().joinToString("\n").ifEmpty { null }
    }
}

/** One swarm as the agents list needs it (GET /api/herdr/swarms): its
 *  coordinator's pane and its other live members' panes. */
data class AgentSwarmTeam(val lead: String, val panes: List<String>) {
    companion object {
        fun from(j: JsonValue): AgentSwarmTeam? {
            val lead = j["coordinatorPane"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            val panes = j["panes"]?.array.orEmpty().mapNotNull { it.string }.filter { it.isNotEmpty() && it != lead }
            return AgentSwarmTeam(lead, panes)
        }

        /** Each lead on this computer whose members are herdr chats here,
         *  from GET /api/lead/all: a legion commander's members sit under its
         *  row as a swarm's workers do (Discord: 毛丁). Alma threads and
         *  another computer's panes (herdr:<computerId>/<pane>) are left out. */
        fun leadTeams(leads: JsonValue?): List<AgentSwarmTeam> {
            return leads?.array.orEmpty().sortedBy { it["ref"]?.string.orEmpty() }.mapNotNull { l ->
                val lead = localPane(l["ref"]?.string) ?: return@mapNotNull null
                val panes = l["children"]?.array.orEmpty().mapNotNull { localPane(it.string) }.filter { it != lead }
                if (panes.isEmpty()) null else AgentSwarmTeam(lead, panes)
            }
        }

        /** The pane of a lead's ref, when it is on the lead's own computer. */
        fun localPane(ref: String?): String? {
            val rest = ref?.removePrefix("herdr:")?.takeIf { it != ref } ?: return null
            return rest.takeIf { it.isNotEmpty() && '/' !in it }
        }

        /** Each worker's or child terminal's tab, to the tab whose row it is
         *  listed under: its coordinator's or parent pane's tab, followed up to
         *  the top ancestor. A member in its parent's own tab is that tab's
         *  further agent. */
        fun under(snapshot: HerdrSnapshot, teams: List<AgentSwarmTeam>): Map<String, String> {
            val direct = HashMap<String, String>()
            for (team in teams) {
                val lead = snapshot.pane(team.lead) ?: continue
                val leadTab = snapshot.tab(lead.tabID) ?: continue
                for (id in team.panes) {
                    val p = snapshot.pane(id) ?: continue
                    if (p.tabID == lead.tabID || p.tabID in direct) continue
                    if (snapshot.tab(p.tabID)?.workspaceID != leadTab.workspaceID) continue
                    direct[p.tabID] = lead.tabID
                }
            }
            for (tab in snapshot.tabs) {
                if (tab.id in direct) continue
                val lead = snapshot.leadPane(tab) ?: continue
                val parentID = lead.parentPaneID ?: continue
                val parent = snapshot.pane(parentID) ?: continue
                if (parent.tabID == tab.id || snapshot.tab(parent.tabID) == null) continue
                direct[tab.id] = parent.tabID
            }
            val out = HashMap<String, String>()
            for ((tab, first) in direct) {
                var home = first
                val seen = hashSetOf(tab)
                var cycle = false
                for (i in 0 until 8) {
                    if (!seen.add(home)) {
                        cycle = true
                        break
                    }
                    val up = direct[home] ?: break
                    if (up == tab) {
                        cycle = true
                        break
                    }
                    home = up
                }
                if (!cycle && home != tab) out[tab] = home
            }
            return out
        }
    }
}
