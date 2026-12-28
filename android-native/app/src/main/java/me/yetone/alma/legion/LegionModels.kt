// A conversation's Legion operation (docs/legion.md, "The battle"): what
// GET /api/legion/op?ref= says about the chat on screen, read again when the
// computer broadcasts `legion_changed`, and how the squad bar and the
// battle sheet read it. The views are in LegionViews.kt.

package me.yetone.alma.legion

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.isActive
import kotlinx.coroutines.withTimeoutOrNull
import me.yetone.alma.lead.LeadL
import me.yetone.alma.networking.ApiError
import me.yetone.alma.networking.LeadComputer
import me.yetone.alma.networking.LeadOpen
import me.yetone.alma.networking.LegionApi
import me.yetone.alma.networking.LegionAsk
import me.yetone.alma.networking.LegionMember
import me.yetone.alma.networking.LegionView
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.L10n
import me.yetone.alma.support.PairingScoped
import java.util.Locale

/** A tapped Legion push with a question: its battle sheet opens once the
 *  conversation it opened shows operation [op]. [at]: when it was tapped,
 *  ms; an old one is dropped. */
data class LegionOpenRequest(val op: String, val ask: String?, val at: Long = System.currentTimeMillis()) {
    fun fresh(now: Long = System.currentTimeMillis()) = now - at < 60_000
}

/** The operation of one conversation ([ref]: `alma:<id>` or `herdr:<pane>`). */
class LegionModel(val ref: String) {
    var view by mutableStateOf<LegionView?>(null); private set
    var error by mutableStateOf<String?>(null)
    var busy by mutableStateOf(false); private set
    private val kick = Channel<Unit>(Channel.CONFLATED)

    fun apply(v: LegionView?) { view = v }

    fun refresh() { kick.trySend(Unit) }

    /** Reads at once, then whenever [refresh] is called (a `legion_changed`
     *  on the threads socket), and every 20 s besides, for a computer whose
     *  socket this phone doesn't hold; every minute while there is none. */
    suspend fun run(api: LegionApi) {
        while (currentCoroutineContext().isActive) {
            var wait = 20_000L
            try {
                val v = api.op(ref)
                view = v?.takeIf { it.op.active }
                if (view == null) wait = 60_000
            } catch (e: CancellationException) {
                throw e
            } catch (_: Throwable) {
                // Unreachable for now: keep what shows, try again later.
                wait = 30_000
            }
            withTimeoutOrNull(wait) { kick.receive() }
        }
    }

    /** An action on the computer; its answer is the operation as it is now. */
    suspend fun call(block: suspend () -> LegionView?) {
        busy = true
        error = null
        try {
            block()?.let { view = it.takeIf { v -> v.op.active } }
        } catch (e: CancellationException) {
            throw e
        } catch (e: ApiError) {
            error = ErrorText.of(e, e.message ?: e.toString())
        } catch (e: Throwable) {
            error = ErrorText.of(e, e.message ?: e.toString())
        }
        busy = false
        refresh()
    }
}

/** What the squad bar says: `Payments · Round 2 · $1.24 / $5`, and the counts. */
data class LegionSummary(
    val name: String,
    val stage: Stage,
    val round: Int,
    val cost: Double,
    val budget: Double,
    /** Members (and the commander) waiting on the user: needs_you, or an open question. */
    val needsYou: Int,
    /** Members at work (starting or working), not waiting on the user. */
    val working: Int,
) {
    /** ToConfirm: the plan is filed and waits for the user's Go. */
    enum class Stage { Briefing, ToConfirm, Round, Paused }
}

/** A squad's unsent task: closing the sheet, or Alma, does not lose it. */
object LegionDraft {
    fun key(squad: String) = "legion.draft.$squad"

    fun text(squad: String): String = PairingScoped.store.get(key(squad)).orEmpty()

    fun keep(text: String, squad: String) = PairingScoped.store.set(key(squad), text.takeIf { it.isNotBlank() })
}

object Legion {
    /** The bar's summary of an operation. */
    fun summary(v: LegionView): LegionSummary {
        val op = v.op
        val waiting = (op.members.filter { it.state == "needs_you" }.map { it.callsign } + op.openAsks.map { it.from }).toSet()
        val working = op.members.count { (it.state == "working" || it.state == "starting") && it.callsign !in waiting }
        val stage = when {
            op.paused -> LegionSummary.Stage.Paused
            op.briefing -> if (op.rounds.isEmpty()) LegionSummary.Stage.Briefing else LegionSummary.Stage.ToConfirm
            else -> LegionSummary.Stage.Round
        }
        return LegionSummary(
            name = v.squad.name.trim().ifEmpty { "Legion" },
            stage = stage,
            round = op.round.coerceAtLeast(1),
            cost = op.cost,
            budget = v.squad.budget,
            needsYou = waiting.size,
            working = working,
        )
    }

    /** `iron-wolf` → `Iron-Wolf`, as the server titles a callsign. */
    fun titleCase(s: String): String {
        val b = StringBuilder(s.length)
        var up = true
        for (c in s) {
            b.append(if (up && c in 'a'..'z') c.uppercaseChar() else c)
            up = c == '-'
        }
        return b.toString()
    }

    /** `$1.24`; a whole budget as `$5`. */
    fun money(d: Double, whole: Boolean = false): String =
        if (whole && d == Math.floor(d)) "$" + d.toLong() else "$" + String.format(Locale.ROOT, "%.2f", d)

    /** `$1.24 / $5`. */
    fun spend(s: LegionSummary): String =
        if (s.budget > 0) money(s.cost) + " / " + money(s.budget, whole = true) else money(s.cost)

    /** The stage word on the bar. */
    fun stage(s: LegionSummary): String = when (s.stage) {
        LegionSummary.Stage.Paused -> LegionL.paused
        LegionSummary.Stage.ToConfirm -> LegionL.toConfirm
        LegionSummary.Stage.Briefing -> LegionL.briefing
        LegionSummary.Stage.Round -> LegionL.round(s.round)
    }

    /** Who asks: the member, or the commander. */
    fun asker(v: LegionView, ask: LegionAsk): String =
        v.op.members.firstOrNull { it.callsign == ask.from }?.let { titleCase(it.callsign) } ?: LegionL.commander

    /** A question that takes any answer: not the agent's own, and not one
     *  with set answers (over budget, sent back too often). */
    fun inWords(ask: LegionAsk): Boolean = !ask.auto && (ask.kind.isNullOrEmpty() || ask.kind == "stall")

    /** `Claude Code · opus`. */
    fun meta(m: LegionMember): String = listOfNotNull(LeadL.agent(m.agent), m.model).joinToString(" · ")

    /** Where a Lead ref opens: an Alma chat, or a herdr chat (on another computer). */
    fun openOf(ref: String?): LeadOpen? {
        val r = ref?.trim().orEmpty()
        if (r.startsWith("alma:")) return r.removePrefix("alma:").removePrefix("//thread/").takeIf { it.isNotEmpty() }?.let { LeadOpen(threadId = it) }
        if (r.startsWith("herdr:")) {
            val rest = r.removePrefix("herdr:")
            val slash = rest.indexOf('/')
            if (slash > 0) {
                val host = rest.substring(0, slash)
                val pane = rest.substring(slash + 1).takeIf { it.isNotEmpty() } ?: return null
                return LeadOpen(pane = pane, computer = LeadComputer(host, host))
            }
            return rest.takeIf { it.isNotEmpty() }?.let { LeadOpen(pane = it) }
        }
        return null
    }

    /** An option as a button says it: the server's own ids read as words. */
    fun option(ask: LegionAsk, o: String): String = when {
        ask.kind == "budget" && o == "raise" -> LegionL.raiseBudget
        ask.kind == "budget" && o == "end" -> LegionL.end
        ask.kind == "rework" && o == "once_more" -> LegionL.onceMore
        ask.kind == "rework" && o == "withdraw" -> LegionL.withdraw
        else -> o
    }
}

// ---- Words (en, zh, ja, ko) ----

object LegionL {
    private val lang: Int get() = when {
        L10n.chinese -> 1
        L10n.choice == L10n.SYSTEM && Locale.getDefault().language == "ja" -> 2
        L10n.korean -> 3
        else -> 0
    }
    private fun p(en: String, zh: String, ja: String, ko: String) = when (lang) { 1 -> L10n.zh(zh); 2 -> ja; 3 -> ko; else -> en }

    val briefing get() = p("Briefing", "简报", "ブリーフィング", "브리핑")
    val paused get() = p("Paused", "已暂停", "一時停止中", "일시 중지됨")
    val toConfirm get() = p("To confirm", "待确认", "確認待ち", "확인 필요")
    val ownWords get() = p("Answer in your own words…", "用你自己的话回答…", "自分の言葉で答える…", "직접 답변 입력…")
    val other get() = p("Other…", "其他…", "その他…", "기타…")
    val answeredInChat get() = p("Already answered in the chat", "已在对话里回答过", "チャットで回答済み", "채팅에서 이미 답변함")
    val send get() = p("Send", "发送", "送信", "보내기")
    fun round(n: Int) = p("Round $n", "第 $n 轮", "ラウンド $n", "라운드 $n")
    val pause get() = p("Pause", "暂停", "一時停止", "일시 중지")
    val resume get() = p("Resume", "继续", "再開", "재개")
    val go get() = p("Go", "出发", "開始", "투입")
    val openConversation get() = p("Open conversation", "打开对话", "会話を開く", "대화 열기")
    val raiseBudget get() = p("Raise budget", "提高预算", "予算を上げる", "예산 늘리기")
    val end get() = p("End", "结束", "終了", "종료")
    val onceMore get() = p("Once more", "再来一次", "もう一度", "한 번 더")
    val withdraw get() = p("Withdraw", "撤下", "撤退", "철수")
    val commander get() = p("Commander", "指挥官", "指揮官", "커맨더")
    val openSquad get() = p("Open the battle", "打开战况", "戦況を開く", "전투 열기")
    val failed get() = p("Couldn't reach the squad", "没能联系上小队", "部隊に届きませんでした", "스쿼드에 연결하지 못했어요")
    fun needsYou(n: Int) = p("$n needs you", "$n 个等你", "$n 件あなた待ち", "입력 필요 ${n}개")
    fun working(n: Int) = p("$n working", "$n 个进行中", "$n 件作業中", "${n}개 작업 중")
    val title get() = p("Legion", "军团", "軍団", "Legion")
    val inOperation get() = p("In operation", "作战中", "作戦中", "작전 중")
    val squads get() = p("Squads", "小队", "部隊", "스쿼드")
    fun members(n: Int) = p(if (n == 1) "1 member" else "$n members", "$n 名成员", "$n 人", "멤버 ${n}명")
    val loadFailed get() = p("Couldn't load the legion", "没能载入军团", "軍団を読み込めませんでした", "Legion을 불러오지 못했어요")
    val empty get() = p("No squads yet", "还没有小队", "部隊はまだありません", "아직 스쿼드가 없어요")
    val emptyHint get() = p("Build a squad in Legion on your computer; it shows up here.", "在电脑上的军团里组建小队，这里就会出现。", "コンピュータの軍団で部隊を作ると、ここに表示されます。", "컴퓨터의 Legion에서 스쿼드를 만들면 여기에 표시돼요.")
    val taskPrompt get() = p("What should the squad do?", "要小队做什么？", "部隊に何をさせますか？", "스쿼드가 무엇을 할까요?")

    fun role(r: String) = when (r) {
        "cmd" -> commander
        "eng" -> p("Engineer", "工程师", "エンジニア", "엔지니어")
        "rev" -> p("Reviewer", "审查员", "レビュアー", "리뷰어")
        "sco" -> p("Scout", "侦察兵", "スカウト", "스카우트")
        else -> r
    }

    fun state(s: String) = when (s) {
        "pending" -> p("Pending", "待命", "待機", "대기 중")
        "withdrawn" -> p("Withdrawn", "已撤下", "撤退済み", "철수함")
        else -> LeadL.state(s)
    }
}
