package herdr

// A title for the turn an agent just finished or stopped in (turn-title.ts):
// the latest turn of a transcript (the user's last ask and what the agent
// said back), the ask itself as a title, and a model's answer cleaned into
// one and checked against what was said.

import (
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/titlequotes"
)

const (
	// TurnTitleTimeoutMS is TURN_TITLE_TIMEOUT_MS: how long a notification
	// waits for its title before going out with the terminal's.
	TurnTitleTimeoutMS = 6_000
	turnUserChars      = 1_200
	turnReplyChars     = 800

	latestTurnFirstWant = 60
	latestTurnStepWant  = 256
	latestTurnMaxPages  = 16

	askTitleChars = 40
)

// LatestTurn is turn-title.ts LatestTurn: the user message that began the
// turn (the cache key), the text a model names it from, and what the user
// asked in it, as they wrote it.
type LatestTurn struct {
	ID    string
	Text  string
	Asked string
}

// JS is the turn as Node's object has it.
func (t *LatestTurn) JS() any {
	if t == nil {
		return nil
	}
	return obj("id", t.ID, "text", t.Text, "asked", t.Asked)
}

var almaLeadNote = lazyre.New(`^Lead mode is (on|off) for this conversation`)

func jsWordChar(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// IsAlmaNote is isAlmaNote: a message Alma itself typed into a herdr chat
// for lead mode (lead/hook.ts's on/off note, lead/core.ts's reports).
func IsAlmaNote(text string) bool {
	t := jsonx.TrimJS(text)
	if strings.HasPrefix(t, "<lead-report>") {
		return true
	}
	m := almaLeadNote.FindStringIndex(t)
	// \b after "conversation".
	return m != nil && (m[1] == len(t) || !jsWordChar(t[m[1]]))
}

func hasText(it *herdrtranscript.Item) bool { return jsonx.TrimJS(it.Text) != "" }

func isAsk(it *herdrtranscript.Item) bool { return it.Kind == "user" && hasText(it) }

// clipUTF16 is clip: s cut to n UTF-16 units and marked. A cut inside a
// surrogate pair drops its half (Node keeps a lone one).
func clipUTF16(s string, n int) string {
	if len(utf16.Encode([]rune(s))) <= n {
		return s
	}
	head, _ := utf16Prefix(s, n)
	return head + "…"
}

func turnText(asked, reply string) string {
	text := "User: " + clipUTF16(asked, turnUserChars)
	if reply != "" {
		text += "\n\nAgent: " + clipUTF16(reply, turnReplyChars)
	}
	return text
}

const (
	uploadMediaExt   = `(?:png|jpe?g|gif|webp|heic|heif|bmp|mp4|mov|webm|mp3|wav|m4a|ogg)`
	uploadSeg        = `(?:uploads[/\\]|pi-clipboard-)`
	followUpMaxRunes = 80
	clauseMaxRunes   = 45
)

var (
	uploadHint       = lazyre.New(`(?i)(?:uploads[/\\]|pi-clipboard-|\[image(?:[` + jsSpace + `]*#[0-9]+)?\])`)
	uploadPathDQ     = lazyre.New(`(?i)"(?:/|[a-zA-Z]:\\)[^"\n]*` + uploadSeg + `[^"\n]*\.` + uploadMediaExt + `"`)
	uploadPathSQ     = lazyre.New(`(?i)'(?:/|[a-zA-Z]:\\)[^'\n]*` + uploadSeg + `[^'\n]*\.` + uploadMediaExt + `'`)
	uploadPathTok    = lazyre.New(`(?i)^(?:/|[a-zA-Z]:\\)[^` + jsSpace + `"'<>]*` + uploadSeg + `[^` + jsSpace + `"'<>]*\.` + uploadMediaExt + `$`)
	uploadPathLead   = lazyre.New(`(?i)^(?:/|[a-zA-Z]:\\)[\x21-\x7e]*` + uploadSeg + `[\x21-\x7e]*\.` + uploadMediaExt)
	uploadToken      = lazyre.New(`[^` + jsSpace + `"'<>]+`)
	imagePlaceholder = lazyre.New(`(?i)\[image(?:[` + jsSpace + `]*#[0-9]+)?\]`)
	bareCommandLine  = lazyre.New(`^[` + jsSpace + `]*/[a-zA-Z0-9:_-]*[` + jsSpace + `]*$`)
	horizSpaces      = lazyre.New(`[ \t]+`)
	clauseSplit      = lazyre.New("[\n,，。！!？?；;、]+")
	edgeTrim         = lazyre.New(`^[` + jsSpace + `"'“”‘’「」*_` + "`" + `>.,!?;:~·—…\-()\[\]【】]+|[` + jsSpace + `"'“”‘’「」*_` + "`" + `>.,!?;:~·—…\-()\[\]【】]+$`)

	followUpEn = lazyre.New(`^(?:(?:please|pls|plz|now|just|then|and|so) ){0,3}(?:continue(?: (?:on|this|it|working|going|the (?:task|work|job)|with (?:this|it|the (?:task|work|job))|from (?:here|there)|where (?:you|we) left off|and (?:finish|ship|push|release|deploy|merge|commit)))?|cont|go on|keep (?:going|working|at it)|carry on|proceed(?: with (?:this|it|the (?:task|work|plan)))?|resume(?: (?:this|it|the (?:task|work)))?|pick up where (?:you|we) left off|go ahead(?: and (?:continue|proceed|resume|do (?:it|that|this)|finish(?: it)?|ship(?: it)?|push(?: it)?|release(?: it)?|deploy(?: it)?|merge(?: it)?|commit))?|go for it|go go|gogo|go|do (?:it|that|this)|let'?s (?:do it|go)|start|begin|next(?: step)?|finish(?: (?:it|up|this|it up))?|wrap (?:it )?up|ok|okay|k|kk|yes|yep|yeah|yup|ya|sure|alright|all right|sounds good|looks good|lgtm|approved?|confirmed?|agreed?|got it|roger|ack|fine|great|cool|nice|awesome|perfect|option [1-9a-d]|choice [1-9a-d]|first one|second one|both|all of them|retry|try again|run again|re-?run|again|one more time|redo|check (?:it|this|again|status|progress)|still not working|not working|doesn'?t work|didn'?t work|still broken|still failing|why did you stop|why stopped|status|progress|any updates?|updates?|are you done|is it done|done yet|how(?:'s| is) it going|what(?:'s| is) the (?:status|progress)|still (?:working|going)|are you (?:there|stuck)|stuck|ping|ship(?: it)?|commit(?: and (?:push|release|deploy|ship))?|push(?: it| and (?:release|deploy|ship))?|release(?: it| now)?|deploy(?: it)?|publish(?: it)?|merge(?: it| and (?:push|release|deploy|ship))?|shipped|released|pushed|deployed)(?: (?:please|pls|plz|now|already|thanks|thank you|thx|ty)){0,2}$`)

	zhPre            = `(?:ok ?|okay ?|好的|好吧|行|嗯嗯?|请|你|您|那就|那|然后|并且|而且|且|直接|赶紧|快点|快|速|马上|立刻|立即|及时|现在就|现在|还是|就|再|先|去|来|帮我|帮忙|麻烦|一定要|务必|都要|都|要|全部|全都|全端|全平台|彻底|一口气|一起|可以|已经|已|是否|并)`
	zhVerb           = `(?:继续|接着|往下|推进|执行|处理|完成|做完|修复|优化|解决|落地|落实|进行|运行|开始|开工|开干|动手|接手|重试|重跑|再试|再来|重新来|重新试|重新执行|重新运行|试试|看看|检查|确认|验证|提交|推送|发个版|发版|发布|上线|合并|批准|做|来|修|改|跑|搞|干|弄|推|看|查|试)`
	zhSuf            = `(?:一下|一哈|一次|一遍|一轮|下去|下来|起来|(?:到 ?)?main|(?:到)?远端|(?:到)?线上|当前(?:的)?(?:任务|工作|步骤|操作|问题|需求|修改|改动|修复)|上一步(?:操作)?|下一步|这个(?:任务|需求|问题|bug)?|完|好|掉|吧|啊|呀|嘛|呢|哦|哈|呗|啦|了|的|么|吗|没|着|到|上|并|它)`
	followUpZhAction = lazyre.New(`^(?:` + zhPre + `{0,3}` + zhVerb + zhSuf + `{0,3}){1,3}$`)
	followUpZhAck    = lazyre.New(`^(?:好的|好啊|好呀|好吧|好|行啊|行吧|行了|行|嗯嗯|嗯|哦哦|哦|可以的|可以|没问题|没毛病|收到|了解|明白|知道了|同意|批准|确认|是的|对的|对|没错|妥了|妥|都行|随便|冲吧|冲|上吧|来吧|走吧|发吧|做吧|做|修吧|干吧|搞吧|去吧|开始吧|开始|开干吧|开干|动手吧|动手|你去做吧|就这么做|就这么办|(?:就)?(?:按|用|选)(?:方案 ?[1-9一二三四a-d]|方案|这个|上面)(?:来|做|吧)?|照(?:这个)?(?:做|来)(?:吧)?|方案 ?[1-9一二三四a-d](?:来|做|吧)?|选 ?[1-9一二三四a-d]|选第 ?[1-9一二三四] ?个?|第 ?[1-9一二三四] ?个|(?:两个|全部|全都|全)?都(?:做|要)(?:吧)?|一起(?:做|来)(?:吧)?|还是不行啊|还是不行|还是报错|不行啊|不行|不对啊|不对|没用|没效果|没生效|还没好吗|还没好|好了没有|做完了没有|完成了没有|修好了没有|搞定了没有|怎么又停了|怎么停了|为什么停了|为啥停了|咋停了|怎么没动静了|没动静了|加油|搞快点|快点|快|速度|(?:当前|现在|目前)?(?:开发|修复|处理|执行|任务|发版|发布)?(?:进度|进展|情况)(?:如何|怎么样|咋样|呢|了)?|(?:现在|目前)?(?:怎么样了|咋样了|怎么了|怎么回事|好了吗|好了没|好没好|做完了吗|做完了没|完成了吗|完成了没|修好了吗|修好了没|改好了吗|改好了没|搞定了吗|搞定了没|结束了吗|结束没|行了吗|可以了吗|有进展吗|有结果了吗|卡住了吗|卡住没|(?:为什么|怎么|为啥)你?卡住了(?:呀|啊|吗|呢)?|你到底做完了没|你做完了没|到底好了没|还在跑吗|还在做吗|还在吗|在吗|在不在))$`)
	followUpJa       = lazyre.New(`^(?:続けてください|続けて|続行してください|続行して|続行|進めてください|進めて|はい|うん|了解です|了解|承知しました|承知|わかりました|分かりました|確認しました|確認|お願いします|お願い|やってください|やって|やり直して|もう一度|リトライ|次へ|進んで|どうなった|終わりましたか|終わった|リリースして|デプロイして|プッシュして)$`)

	genericTitleZh = lazyre.New(`^(?:(?:用户|对方)?(?:要求|请求|让|催促|催|希望|示意|指示|说|回复|询问|确认|查看|提醒)|(?:提交|请求|批准|催促))?(?:请)?(?:继续|接着|恢复|重试|执行|推进|完成|处理|确认|同意|批准|发版|发布|上线|提交|推送|赶紧发版|是否已?发版|是否彻底全端发版|全端是否已?发版|是否完成|全部提交并发版|可以开干|修复发版进度|发版情况|发版请求|进度卡住(?:与|和)?是否完成|上传图片路径|图片上传路径|截图路径|当前(?:开发|任务|工作)?(?:进度|进展)|(?:执行|继续)?(?:当前|上一步|上一个|之前的?|原有)?(?:的)?(?:任务|工作|操作|步骤|流程|处理|执行|推进|进行|对话|会话|请求)){1,2}(?:的)?(?:任务|工作|操作|步骤|流程|请求|情况|进度)?$`)
	genericTitleEn = lazyre.New(`^(?:(?:the )?(?:user )?(?:asks?|requests?|wants?|tells?|prompts?|says?) (?:the )?(?:agent |assistant )?(?:to )?(?:continue|proceed|resume|keep going|go on|retry|try again|finish|ship|release|push|commit)(?: (?:with )?(?:the )?(?:current |previous )?(?:task|work|step|operation|process))?|(?:continue|proceed|resume|keep going|go on|retry)(?: (?:with )?(?:the )?(?:current |previous )?(?:task|work|step|operation|process|where you left off))?|(?:status|progress|release) (?:check|update|inquiry|request)|(?:(?:png|jpe?g|gif|webp|image|screenshot|file|media) )?(?:upload|file) path|uploaded (?:image|screenshot|file|media)(?: (?:file )?path)?)$`)
	genericTitleJa = lazyre.New(`^(?:ユーザー(?:が|の))?(?:続行|継続|再開|リトライ)(?:を?(?:要求|依頼|希望|指示))?$`)
)

// StripUploadPaths is stripUploadPaths: removes Alma media upload paths and
// `[Image #N]` placeholders, leaving the user's words.
func StripUploadPaths(text string) string {
	if !uploadHint.MatchString(text) {
		return text
	}
	cleaned := uploadPathDQ.ReplaceAllString(text, " ")
	cleaned = uploadPathSQ.ReplaceAllString(cleaned, " ")
	cleaned = imagePlaceholder.ReplaceAllString(cleaned, " ")
	cleaned = uploadToken.ReplaceAllStringFunc(cleaned, func(tok string) string {
		if uploadPathTok.MatchString(tok) {
			return ""
		}
		if m := uploadPathLead.FindString(tok); m != "" && len(tok) > len(m) && tok[len(m)] >= 0x80 {
			return tok[len(m):]
		}
		return tok
	})
	if cleaned == text {
		return text
	}
	var lines []string
	for _, l := range strings.Split(cleaned, "\n") {
		l = jsonx.TrimJS(horizSpaces.ReplaceAllString(l, " "))
		if l != "" {
			lines = append(lines, l)
		}
	}
	return jsonx.TrimJS(strings.Join(lines, "\n"))
}

func splitClauses(s string) []string {
	var out []string
	for _, part := range clauseSplit.Split(s, -1) {
		c := lowerJS(edgeTrim.ReplaceAllString(jsonx.TrimJS(jsSpaces.ReplaceAllString(part, " ")), ""))
		if c != "" {
			out = append(out, c)
		}
	}
	return out
}

func isFollowUpClause(c string) bool {
	if utf8.RuneCountInString(c) > clauseMaxRunes {
		return false
	}
	return followUpEn.MatchString(c) || followUpZhAck.MatchString(c) || followUpZhAction.MatchString(c) || followUpJa.MatchString(c)
}

// IsFollowUpAsk is isFollowUpAsk: whether a user message is only a short
// continuation, acknowledgement, status check, topic-less ship command, bare
// slash command or media-only upload.
func IsFollowUpAsk(text string) bool {
	var kept []string
	for _, l := range strings.Split(StripUploadPaths(text), "\n") {
		if !bareCommandLine.MatchString(l) {
			kept = append(kept, l)
		}
	}
	stripped := jsonx.TrimJS(strings.Join(kept, "\n"))
	if stripped == "" {
		return true
	}
	if utf8.RuneCountInString(stripped) > followUpMaxRunes {
		return false
	}
	clauses := splitClauses(stripped)
	if len(clauses) == 0 {
		return true
	}
	for _, c := range clauses {
		if !isFollowUpClause(c) {
			return false
		}
	}
	return true
}

// IsGenericTurnTitle is isGenericTurnTitle: whether a candidate title is
// generic continuation / meta filler that names no concrete topic.
func IsGenericTurnTitle(title string) bool {
	s := jsonx.TrimJS(title)
	if s == "" || utf8.RuneCountInString(s) > followUpMaxRunes {
		return false
	}
	clauses := splitClauses(s)
	if len(clauses) == 0 {
		return true
	}
	for _, c := range clauses {
		if isFollowUpClause(c) {
			continue
		}
		if utf8.RuneCountInString(c) <= clauseMaxRunes && (genericTitleZh.MatchString(c) || genericTitleEn.MatchString(c) || genericTitleJa.MatchString(c)) {
			continue
		}
		return false
	}
	return true
}

func isSubstantiveAsk(it *herdrtranscript.Item) bool {
	return isAsk(it) && !IsAlmaNote(it.Text) && !IsFollowUpAsk(it.Text)
}

func withoutAlmaNotes(all []*herdrtranscript.Item) []*herdrtranscript.Item {
	var items []*herdrtranscript.Item
	skipping := false
	for _, it := range all {
		if isAsk(it) {
			skipping = IsAlmaNote(it.Text)
		}
		if !skipping {
			items = append(items, it)
		}
	}
	return items
}

func firstSubstantiveTurn(all []*herdrtranscript.Item, tailReply string) *LatestTurn {
	items := withoutAlmaNotes(all)
	first := -1
	for i, it := range items {
		if isSubstantiveAsk(it) {
			first = i
			break
		}
	}
	if first < 0 {
		return nil
	}
	last := first
	for last+1 < len(items) && isSubstantiveAsk(items[last+1]) {
		last++
	}
	var asks []string
	for _, it := range items[first : last+1] {
		if t := StripUploadPaths(jsonx.TrimJS(it.Text)); t != "" {
			asks = append(asks, t)
		}
	}
	asked := strings.Join(asks, "\n\n")
	reply := tailReply
	if reply == "" {
		for i := last + 1; i < len(items); i++ {
			it := items[i]
			if isAsk(it) {
				break
			}
			if it.Kind == "assistant" && hasText(it) {
				reply = jsonx.TrimJS(it.Text)
			}
		}
	}
	return &LatestTurn{ID: items[first].ID, Text: turnText(asked, reply), Asked: asked}
}

// LatestTurnOf is latestTurn: the latest substantive turn in items, walking
// past Alma's own notes and short continuation/follow-up nudges; nil for none.
func LatestTurnOf(all []*herdrtranscript.Item) *LatestTurn {
	items := withoutAlmaNotes(all)
	tailReply := ""
	replyOwnerID := ""
	u := -1
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if isAsk(it) {
			if IsFollowUpAsk(it.Text) {
				if tailReply != "" {
					replyOwnerID = it.ID
				}
				continue
			}
			u = i
			break
		}
		if tailReply == "" && it.Kind == "assistant" && hasText(it) {
			tailReply = jsonx.TrimJS(it.Text)
		}
	}
	if u >= 0 {
		// Messages sent in a row (or absorbed mid-turn) are one ask.
		first := u
		for first > 0 && isSubstantiveAsk(items[first-1]) {
			first--
		}
		var asks []string
		for _, it := range items[first : u+1] {
			if t := StripUploadPaths(jsonx.TrimJS(it.Text)); t != "" {
				asks = append(asks, t)
			}
		}
		asked := strings.Join(asks, "\n\n")
		return &LatestTurn{ID: items[first].ID, Text: turnText(asked, tailReply), Asked: asked}
	}
	if tailReply != "" && replyOwnerID != "" {
		return &LatestTurn{ID: replyOwnerID, Text: "Agent: " + clipUTF16(tailReply, turnReplyChars), Asked: ""}
	}
	return nil
}

// TurnTailReader is TranscriptTailReader (herdrtranscript.Transcript).
type TurnTailReader interface {
	ReadBefore(end int64, want int) (*herdrtranscript.Page, error)
}

// TurnHeadReader is the optional head reader on a TurnTailReader
// (herdrtranscript.Transcript.ReadHead).
type TurnHeadReader interface {
	ReadHead(want int) ([]*herdrtranscript.Item, error)
}

// ReadLatestTurn is readLatestTurn with its default page sizes.
func ReadLatestTurn(t TurnTailReader) (*LatestTurn, error) {
	return ReadLatestTurnPages(t, latestTurnFirstWant, latestTurnStepWant, latestTurnMaxPages)
}

// ReadLatestTurnPages is readLatestTurn: the latest substantive turn that
// isn't an Alma note or short follow-up nudge, read backwards from the end a
// page at a time until a real ask turns up — falling back to the transcript's
// head when the page budget ends before the file start. An error is the
// read's (Node's throw).
func ReadLatestTurnPages(t TurnTailReader, firstWant, stepWant, maxPages int) (*LatestTurn, error) {
	end := int64(-1)
	var tail turnTail
	for pageNo := 0; pageNo < maxPages; pageNo++ {
		want := stepWant
		if pageNo == 0 {
			want = firstWant
		}
		page, err := t.ReadBefore(end, want)
		if err != nil {
			return nil, err
		}
		if u := tailAsk(&tail, page.Items); u >= 0 {
			return turnAsked(t, page, u, tail.reply, stepWant, maxPages-pageNo-1)
		}
		if page.Start == 0 {
			return replyTurn(&tail), nil
		}
		if end >= 0 && page.Start >= end {
			break
		}
		end = page.Start
	}
	return headTurn(t, &tail, firstWant)
}

// turnTail is what was told so far by reading back from the end: the
// agent's last reply, and the short nudge it answers, if it answers one.
type turnTail struct {
	reply, ownerID string
	afterFollowUp  bool
}

// tailAsk goes back over items, which come right before those seen, to the
// ask of the latest turn: its place in items, or -1 when it is further back.
func tailAsk(tail *turnTail, items []*herdrtranscript.Item) int {
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if isAsk(it) {
			if IsAlmaNote(it.Text) {
				// Replies directly after an Alma lead-mode note belong to that note.
				if !tail.afterFollowUp {
					tail.reply = ""
					tail.ownerID = ""
				}
				continue
			}
			if IsFollowUpAsk(it.Text) {
				if tail.reply != "" {
					tail.afterFollowUp = true
					tail.ownerID = it.ID
				}
				continue
			}
			return i
		}
		if tail.reply == "" && it.Kind == "assistant" && hasText(it) {
			tail.reply = jsonx.TrimJS(it.Text)
		}
	}
	return -1
}

// turnAsked is the turn whose ask is page's item u, with those sent in a
// row before it, for which up to pages more pages are read.
func turnAsked(t TurnTailReader, page *herdrtranscript.Page, u int, reply string, stepWant, pages int) (*LatestTurn, error) {
	items := page.Items
	first := u
	for first > 0 && isSubstantiveAsk(items[first-1]) {
		first--
	}
	type ask struct{ id, text string }
	var asks []ask
	for _, it := range items[first : u+1] {
		asks = append(asks, ask{it.ID, StripUploadPaths(jsonx.TrimJS(it.Text))})
	}
	curStart := page.Start
	for ; first == 0 && curStart > 0 && pages > 0; pages-- {
		prev, err := t.ReadBefore(curStart, stepWant)
		if err != nil {
			return nil, err
		}
		if prev.Start >= curStart {
			break
		}
		pi := prev.Items
		k := len(pi)
		for k > 0 && isSubstantiveAsk(pi[k-1]) {
			k--
		}
		if k < len(pi) {
			var more []ask
			for _, it := range pi[k:] {
				more = append(more, ask{it.ID, StripUploadPaths(jsonx.TrimJS(it.Text))})
			}
			asks = append(more, asks...)
		}
		first = k
		curStart = prev.Start
		if k > 0 || len(pi) == 0 {
			break
		}
	}
	var texts []string
	for _, a := range asks {
		if a.text != "" {
			texts = append(texts, a.text)
		}
	}
	asked := strings.Join(texts, "\n\n")
	return &LatestTurn{ID: asks[0].id, Text: turnText(asked, reply), Asked: asked}, nil
}

// headTurn is the turn of a session whose latest ask is further back than
// is read: the one it began with.
func headTurn(t TurnTailReader, tail *turnTail, want int) (*LatestTurn, error) {
	if hr, ok := t.(TurnHeadReader); ok {
		head, err := hr.ReadHead(want)
		if err != nil {
			return nil, err
		}
		if original := firstSubstantiveTurn(head, tail.reply); original != nil {
			return original, nil
		}
	}
	return replyTurn(tail), nil
}

// replyTurn is the turn of a session that has only nudges: the reply.
func replyTurn(tail *turnTail) *LatestTurn {
	if tail.reply == "" || tail.ownerID == "" {
		return nil
	}
	return &LatestTurn{ID: tail.ownerID, Text: "Agent: " + clipUTF16(tail.reply, turnReplyChars), Asked: ""}
}

// pastePlaceholder is PASTE_PLACEHOLDER: what stands in for pasted text
// (`<pasted_content id="…">` tags around a task sent with `alma herdr
// new`, Claude Code's `[Pasted text #1 +20 lines]`). A chat named after
// the tag line read `<pasted content id="bb30"` on its card.
var pastePlaceholder = lazyre.New(`(?i)</?\\?pasted[_ -]?content\b[^>\n]*>?|\[pasted text #[0-9]+(?: \+[0-9]+ lines?)?\]`)

var (
	askMarks     = lazyre.New("[*_`#>]+")
	bareCommand  = lazyre.New(`^/[a-zA-Z0-9:_-]*$`)
	titleTag     = lazyre.New(`</?[a-zA-Z][^>]*>`)
	titlePrefix  = lazyre.New(`^(?:[tT][iI][tT][lL][eE]|标题)[` + jsSpace + `]*[:：][` + jsSpace + `]*`)
	titleEdges   = lazyre.New(`^[*#` + jsSpace + `]+|[*` + jsSpace + `.。]+$`)
	titleStops   = lazyre.New(`[.。]+$`)
	groundedCJK  = lazyre.New(`[\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}]+`)
	groundedWord = lazyre.New(`[a-z0-9]{4,}`)
)

// AskTitle is askTitle: the user's own words as a turn's title, for when no
// tool model names it: the ask's first line that isn't a bare slash
// command, on one line, clipped; "" for none.
func AskTitle(asked string) string {
	cleaned := StripUploadPaths(asked)
	if IsFollowUpAsk(cleaned) {
		return ""
	}
	line := ""
	for _, l := range strings.Split(cleaned, "\n") {
		l = jsonx.TrimJS(jsSpaces.ReplaceAllString(askMarks.ReplaceAllString(pastePlaceholder.ReplaceAllString(l, " "), " "), " "))
		if l != "" && !bareCommand.MatchString(l) {
			line = l
			break
		}
	}
	if line == "" {
		return ""
	}
	chars := []rune(line)
	if len(chars) > askTitleChars {
		return strings.TrimRightFunc(string(chars[:askTitleChars]), func(r rune) bool { return jsSpaces.MatchString(string(r)) }) + "…"
	}
	return line
}

// CleanTitle is cleanTitle: a model's answer as a one-line title, "" when
// nothing usable is left.
func CleanTitle(raw string) string {
	line := ""
	for _, l := range strings.Split(raw, "\n") {
		if l = jsonx.TrimJS(l); l != "" {
			line = l
			break
		}
	}
	t := titleTag.ReplaceAllString(line, " ")
	t = titlePrefix.ReplaceAllString(t, "")
	t = jsonx.TrimJS(titleEdges.ReplaceAllString(t, ""))
	// Quotes go only as a pair around the whole title: `"Open in" menu` keeps its term.
	u := jsonx.TrimJS(titleStops.ReplaceAllString(titlequotes.UnquoteTitle(t), ""))
	if u == "" || len(utf16.Encode([]rune(u))) > 80 || IsGenericTurnTitle(u) {
		return ""
	}
	return u
}

// lowerJS is toLowerCase (İ is i and a combining dot, as in JS).
func lowerJS(s string) string {
	return strings.ToLower(strings.ReplaceAll(s, "İ", "i̇"))
}

// Grounded is grounded: title when it shares something with what was said
// (a pair of CJK characters, or the start of a Latin word) or has nothing
// to check, "" when a weak model made it up.
func Grounded(title, turn string) string {
	if title == "" {
		return ""
	}
	text := lowerJS(turn)
	var pairs []string
	for _, run := range groundedCJK.FindAllString(title, -1) {
		rs := []rune(run)
		for i := 1; i < len(rs); i++ {
			pairs = append(pairs, string(rs[i-1:i+1]))
		}
	}
	var words []string
	for _, w := range groundedWord.FindAllString(lowerJS(title), -1) {
		words = append(words, w[:4])
	}
	if len(pairs) == 0 && len(words) == 0 {
		return title
	}
	for _, p := range pairs {
		if strings.Contains(text, p) {
			return title
		}
	}
	for _, w := range words {
		if strings.Contains(text, w) {
			return title
		}
	}
	return ""
}

const (
	// TurnTitleConcurrency is TURN_TITLE_CONCURRENCY: how many turns are
	// summarized at once; the rest wait their turn.
	TurnTitleConcurrency = 2
	// turnTitleCacheSize is CACHE_SIZE: titles kept, in memory and in the file.
	turnTitleCacheSize   = 500
	turnTitleSaveDelayMS = 1_000
)

// TurnSummarizer is TurnSummarizer: turns the text of one turn into a short
// title ("" for null) and calls done once, from any goroutine.
type TurnSummarizer func(turn string, done func(raw string, err error))

// TurnTitlesOptions are TurnTitles' model, file and clock.
type TurnTitlesOptions struct {
	Summarize TurnSummarizer
	// TimeoutMS is how long a notification waits (0: TurnTitleTimeoutMS).
	TimeoutMS float64
	// File keeps the titles ("" for none).
	File string
	// Concurrency is how many run at once (0: TurnTitleConcurrency).
	Concurrency int
	// After is setTimeout (nil: time.AfterFunc).
	After func(ms float64, f func()) (stop func())
	// Warn is console.warn (nil: log.Printf).
	Warn func(format string, args ...any)
}

type ttJob struct {
	urgent    bool
	key, text string
}

type ttEntry struct {
	job     *ttJob
	waiters []func(string)
}

// TurnTitles is turn-title.ts TurnTitles: names turns with the tool model,
// a few at a time (a notification's first), every title kept in a file so
// a restart doesn't ask for it again.
type TurnTitles struct {
	o TurnTitlesOptions

	mu        sync.Mutex
	keys      []string
	cache     map[string]string
	pending   map[string]*ttEntry
	queue     []*ttJob
	running   int
	saveTimer func()
	// unusable are the turns the model answered with no usable title, this
	// run.
	unusable map[string]bool
}

// NewTurnTitles reads the titles kept in o.File.
func NewTurnTitles(o TurnTitlesOptions) *TurnTitles {
	if o.TimeoutMS == 0 {
		o.TimeoutMS = TurnTitleTimeoutMS
	}
	if o.Concurrency == 0 {
		o.Concurrency = TurnTitleConcurrency
	}
	t := &TurnTitles{o: o, cache: map[string]string{}, pending: map[string]*ttEntry{}, unusable: map[string]bool{}}
	if o.File != "" {
		t.load()
	}
	return t
}

func (t *TurnTitles) warn(format string, args ...any) {
	if t.o.Warn != nil {
		t.o.Warn(format, args...)
		return
	}
	log.Printf(format, args...)
}

func (t *TurnTitles) after(ms float64, f func()) func() {
	if t.o.After != nil {
		return t.o.After(ms, f)
	}
	tm := time.AfterFunc(time.Duration(ms*float64(time.Millisecond)), f)
	return func() { tm.Stop() }
}

func (t *TurnTitles) cacheSet(key, title string) {
	if _, ok := t.cache[key]; !ok {
		t.keys = append(t.keys, key)
	}
	t.cache[key] = title
}

// TitleOfAsync is titleOf: done gets the title of the turn (id, text) in
// session, "" when the model is unavailable, fails or is too slow. A
// timeoutMS of +Inf is background naming: it waits however long the queue
// is, behind every notification (0: the notification's TimeoutMS).
func (t *TurnTitles) TitleOfAsync(session, id, text string, timeoutMS float64, done func(string)) {
	if timeoutMS == 0 {
		timeoutMS = t.o.TimeoutMS
	}
	urgent := !math.IsInf(timeoutMS, 0) && !math.IsNaN(timeoutMS)
	key := session + "\x00" + id
	t.mu.Lock()
	if hit := t.cache[key]; hit != "" {
		t.mu.Unlock()
		done(hit)
		return
	}
	entry := t.pending[key]
	var start []*ttJob
	if entry == nil {
		job := &ttJob{urgent: urgent, key: key, text: text}
		entry = &ttEntry{job: job}
		t.pending[key] = entry
		start = t.enqueueLocked(job)
	} else if urgent && entry.job != nil && !entry.job.urgent {
		// A notification now waits on a turn the background queued: it goes first.
		for i, j := range t.queue {
			if j == entry.job {
				t.queue = append(t.queue[:i:i], t.queue[i+1:]...)
				entry.job.urgent = true
				start = t.enqueueLocked(entry.job)
				break
			}
		}
	}
	if !urgent {
		entry.waiters = append(entry.waiters, done)
	} else {
		// A slow model doesn't hold the notification; a later alert in this turn gets the name.
		var once sync.Once
		answer := func(s string) { once.Do(func() { done(s) }) }
		stop := t.after(timeoutMS, func() { answer("") })
		entry.waiters = append(entry.waiters, func(s string) { stop(); answer(s) })
	}
	t.mu.Unlock()
	t.start(start)
}

// Unusable is whether the model did answer for a turn, with no title that
// can be used: asked again right away it would say much the same. It isn't
// when the call failed or there is no tool model.
func (t *TurnTitles) Unusable(session, id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.unusable[session+"\x00"+id]
}

// TitleOf is TitleOfAsync, waiting for the answer.
func (t *TurnTitles) TitleOf(session, id, text string, timeoutMS float64) string {
	ch := make(chan string, 1)
	t.TitleOfAsync(session, id, text, timeoutMS, func(s string) { ch <- s })
	return <-ch
}

func (t *TurnTitles) enqueueLocked(job *ttJob) []*ttJob {
	if job.urgent {
		at := len(t.queue)
		for i, j := range t.queue {
			if !j.urgent {
				at = i
				break
			}
		}
		t.queue = append(t.queue[:at:at], append([]*ttJob{job}, t.queue[at:]...)...)
	} else {
		t.queue = append(t.queue, job)
	}
	return t.nextLocked()
}

// nextLocked takes the jobs that may run now off the queue; the caller
// starts them (start) once the lock is let go.
func (t *TurnTitles) nextLocked() []*ttJob {
	var out []*ttJob
	for t.running < t.o.Concurrency && len(t.queue) > 0 {
		job := t.queue[0]
		t.queue = t.queue[1:]
		t.running++
		if e := t.pending[job.key]; e != nil {
			e.job = nil
		}
		out = append(out, job)
	}
	return out
}

func (t *TurnTitles) start(jobs []*ttJob) {
	for _, job := range jobs {
		job := job
		var once sync.Once
		t.o.Summarize(job.text, func(raw string, err error) {
			once.Do(func() { t.finish(job, raw, err) })
		})
	}
}

func (t *TurnTitles) finish(job *ttJob, raw string, err error) {
	title := ""
	if err != nil {
		t.warn("[herdr] summarizing a turn failed: %v", err)
	} else {
		title = Grounded(CleanTitle(raw), job.text)
	}
	t.mu.Lock()
	entry := t.pending[job.key]
	delete(t.pending, job.key)
	if title != "" {
		delete(t.unusable, job.key)
		t.cacheSet(job.key, title)
		for len(t.keys) > turnTitleCacheSize {
			delete(t.cache, t.keys[0])
			t.keys = t.keys[1:]
		}
		t.scheduleSaveLocked()
	} else if err == nil && jsonx.TrimJS(raw) != "" {
		t.unusable[job.key] = true
	}
	var waiters []func(string)
	if entry != nil {
		waiters = entry.waiters
	}
	t.running--
	next := t.nextLocked()
	t.mu.Unlock()
	for _, w := range waiters {
		w(title)
	}
	t.start(next)
}

func (t *TurnTitles) load() {
	raw, err := os.ReadFile(t.o.File)
	if err != nil {
		return
	}
	v, err := jsonx.Parse(raw)
	if err != nil {
		return
	}
	saved, ok := v.([]any)
	if !ok {
		return
	}
	if len(saved) > turnTitleCacheSize {
		saved = saved[len(saved)-turnTitleCacheSize:]
	}
	for _, e := range saved {
		pair, ok := e.([]any)
		if !ok || len(pair) < 2 {
			continue
		}
		k, ok1 := pair[0].(string)
		title, ok2 := pair[1].(string)
		if ok1 && ok2 && title != "" && !IsGenericTurnTitle(title) {
			t.cacheSet(k, title)
		}
	}
}

func (t *TurnTitles) scheduleSaveLocked() {
	if t.o.File == "" || t.saveTimer != nil {
		return
	}
	t.saveTimer = t.after(turnTitleSaveDelayMS, func() {
		t.mu.Lock()
		t.saveTimer = nil
		t.saveLocked()
		t.mu.Unlock()
	})
}

// Save is save: writes the titles now (a quit that shouldn't lose the last few).
func (t *TurnTitles) Save() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.saveLocked()
}

func (t *TurnTitles) saveLocked() {
	if t.o.File == "" {
		return
	}
	pairs := make([]any, len(t.keys))
	for i, k := range t.keys {
		pairs[i] = []any{k, t.cache[k]}
	}
	err := os.MkdirAll(filepath.Dir(t.o.File), 0o755)
	if err == nil {
		tmp := t.o.File + ".tmp"
		if err = os.WriteFile(tmp, jsonx.Marshal(pairs), 0o644); err == nil {
			err = os.Rename(tmp, t.o.File)
		}
	}
	if err != nil {
		t.warn("[herdr] saving turn titles failed: %v", err)
	}
}
