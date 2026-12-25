package herdr

// The replies a finished turn suggests, as a row of chips over the
// composer: Claude Code's own next prompt, then the replies the server's
// tool model wrote for the turn (POST /api/herdr/replies), each sent with
// one tap. Without a tool model (or on an older Mac) they are read out of
// the agent's last message: what it offered to do ("我可以把…", "Want me to
// push it?"), as the person would ask for it. iOS's AgentReplies.swift,
// Android's AgentReplies.kt.

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// RepliesLimit is how many chips a turn shows at most: a row, not a list.
const RepliesLimit = 3

// ReplyChips is the chips for a turn: the suggestion first, then replies,
// without repeats, at most RepliesLimit in all (the suggestion always
// kept).
func ReplyChips(suggestion string, replies []string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		k := strings.ToLower(s)
		if s == "" || seen[k] || len(out) >= RepliesLimit {
			return
		}
		seen[k] = true
		out = append(out, s)
	}
	if suggestion != "" {
		add(stripReplyMarkup(suggestion))
	}
	for _, r := range replies {
		add(r)
	}
	return out
}

// ReplyOffers is what the agent offered to do next in text, as the person
// would ask for it.
func ReplyOffers(text string) []string {
	var out []string
	for _, s := range replySentences(stripReplyMarkup(text)) {
		o, ok := replyOffer(s)
		if !ok {
			continue
		}
		dup := false
		for _, e := range out {
			dup = dup || e == o
		}
		if !dup {
			out = append(out, o)
		}
		if len(out) == RepliesLimit {
			break
		}
	}
	return out
}

var (
	replyFence  = lazyre.New("```[\\s\\S]*?```")
	replyTick   = lazyre.New("`([^`\n]*)`")
	replyLink   = lazyre.New(`\[([^\]\n]*)\]\([^)\n]*\)`)
	replyStrong = lazyre.New(`\*\*(.+?)\*\*|__(.+?)__|~~(.+?)~~`)
	replyEm     = lazyre.New(`(^|[^\w*])\*([^\s*][^*\n]*?)\*`)
	replyLead   = lazyre.New(`^[-*•>\s]+|^\d+[.)、]\s*`)
)

// stripReplyMarkup: code says nothing about offers, and its "?" ends no
// sentence. A chip is plain text, sent as typed: **bold**, ~~strike~~ and
// [links](…) are their words alone.
func stripReplyMarkup(t string) string {
	t = replyFence.ReplaceAllString(t, "\n")
	t = replyTick.ReplaceAllString(t, "$1")
	t = replyLink.ReplaceAllString(t, "$1")
	t = replyStrong.ReplaceAllString(t, "$1$2$3")
	return replyEm.ReplaceAllString(t, "$1$2")
}

func replySentences(text string) []string {
	var out []string
	var cur []rune
	flush := func() { out = append(out, string(cur)); cur = cur[:0] }
	for _, ch := range text {
		switch {
		case ch == '\n' || ch == '。' || ch == '！' || ch == '？' || ch == '?' || ch == '!':
			if ch == '？' || ch == '?' {
				cur = append(cur, '?')
			}
			flush()
		case ch == '.' && (len(cur) == 0 || !unicode.IsDigit(cur[len(cur)-1])):
			// "0.4.1444" stays one word; ". " ends an English sentence.
			flush()
		default:
			cur = append(cur, ch)
		}
	}
	flush()
	var kept []string
	for _, s := range out {
		s = replyLead.ReplaceAllString(strings.TrimSpace(s), "")
		if s != "" {
			kept = append(kept, s)
		}
	}
	return kept
}

// Chinese openers, longest first: what follows is the offer.
var zhReplyTriggers = []string{"需要的话我可以", "如果需要我可以", "我也可以", "我还可以", "我可以再", "要不要我", "需要我", "我可以", "要我", "要不要"}

// zhAskOnly openers offer only in a question: "要不要" alone is as often
// "要不要紧" or "要不要改由你决定".
var zhAskOnly = map[string]bool{"要不要我": true, "需要我": true, "要我": true, "要不要": true}

// zhReplyAfter: an opener starts a clause after these too ("需要的话，
// 我可以…" is caught by the comma; "你愿意的话我可以…" by 的话).
var zhReplyAfter = []string{"的话", "愿意", "如果", "要是", "另外", "然后", "接下来", "下一步", "此外", "或者", "所以", "现在", "之后", "你"}

var zhReplyLeads = []string{"再帮你", "帮你", "顺手", "顺便", "再", "直接", "接着", "继续"}

// "我可以确认…" reports, it doesn't offer.
var zhNonOffers = []string{"确认", "肯定", "保证", "看到", "看出", "想到", "推测", "判断", "说明", "告诉你", "理解", "说"}

var (
	zhReplyTail = lazyre.New(`(吗|呢|吧|嘛)?\??$`)
	zhReplyAsk  = lazyre.New(`[，,]\s*(你看|你觉得|要不要|如何|怎么样|可以吗|好吗).*$`)
)

func zhClauseStart(before string) bool {
	if before == "" {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(before)
	if strings.ContainsRune("，,：:；;、（( ", r) {
		return true
	}
	for _, a := range zhReplyAfter {
		if strings.HasSuffix(before, a) {
			return true
		}
	}
	return false
}

// zhOffer: found is whether the sentence holds a Chinese opener at all; a
// sentence with one is never read as English.
func zhOffer(s string) (offer string, found bool) {
	asks := strings.HasSuffix(s, "?")
	for i := range s {
		for _, t := range zhReplyTriggers {
			if !strings.HasPrefix(s[i:], t) || !zhClauseStart(s[:i]) {
				continue
			}
			rest := s[i+len(t):]
			// "不需要我们手动处理" is no offer, nor is "需要我们…".
			if strings.HasPrefix(rest, "们") || (zhAskOnly[t] && !asks) {
				continue
			}
			for _, l := range zhReplyLeads {
				if strings.HasPrefix(rest, l) && utf8.RuneCountInString(rest) > utf8.RuneCountInString(l)+3 {
					rest = rest[len(l):]
					break
				}
			}
			for _, n := range zhNonOffers {
				if strings.HasPrefix(rest, n) {
					return "", true
				}
			}
			rest = zhReplyTail.ReplaceAllString(rest, "")
			rest = zhReplyAsk.ReplaceAllString(rest, "")
			o, ok := tidyReply(rest, true)
			if !ok {
				return "", true
			}
			return o, true
		}
	}
	return "", false
}

// English openers, matched case-insensitively at a word's start.
var enReplyTriggers = []string{"would you like me to ", "do you want me to ", "let me know if you'd like me to ", "let me know if you want me to ",
	"if you'd like, i can ", "if you want, i can ", "if you like, i can ", "want me to ", "should i ", "shall i ",
	"i can also ", "i could also ", "i can ", "i could "}

// enClauseOnly openers offer only as a clause's start: "This means I can
// drop it" offers nothing.
var enClauseOnly = map[string]bool{"i can also ": true, "i could also ": true, "i can ": true, "i could ": true}

var enNonOffers = []string{"confirm", "see ", "tell ", "say ", "understand", "not ", "only ", "think", "imagine", "guess", "also see"}

var (
	enReplyTail = lazyre.New(`\s*\??$`)
	enReplyPad  = lazyre.New(`(?i)\s+(if you (like|want|'d like)|too|as well|next|for you|instead)\s*$`)
	enReplyLet  = lazyre.New(`(?i)\s*[,—–-]\s*(just )?let me know.*$`)
)

func enOffer(s string) (string, bool) {
	rs := []rune(s)
	lower := make([]rune, len(rs))
	for i, r := range rs {
		if r == '’' {
			r = '\''
		}
		lower[i] = unicode.ToLower(r)
	}
	ls := string(lower)
	for _, t := range enReplyTriggers {
		for from := 0; ; {
			k := strings.Index(ls[from:], t)
			if k < 0 {
				break
			}
			at := from + k
			from = at + 1
			before := strings.TrimRight(ls[:at], " ")
			if at > 0 {
				last, _ := utf8.DecodeLastRuneInString(ls[:at])
				if enClauseOnly[t] {
					b, _ := utf8.DecodeLastRuneInString(before)
					if before != "" && !strings.ContainsRune(",;:(—–", b) {
						continue
					}
				} else if last != ' ' && last != ',' && last != '(' {
					continue
				}
			}
			start := utf8.RuneCountInString(ls[:at]) + utf8.RuneCountInString(t)
			rest := string(rs[start:])
			rl := strings.ToLower(rest)
			for _, n := range enNonOffers {
				if strings.HasPrefix(rl, n) {
					return "", false
				}
			}
			rest = enReplyTail.ReplaceAllString(rest, "")
			rest = enReplyPad.ReplaceAllString(rest, "")
			rest = enReplyLet.ReplaceAllString(rest, "")
			return tidyReply(rest, false)
		}
	}
	return "", false
}

func replyOffer(s string) (string, bool) {
	if o, found := zhOffer(s); found {
		return o, o != ""
	}
	return enOffer(s)
}

func tidyReply(s string, zh bool) (string, bool) {
	t := strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("，,：:；;", r) })
	n := utf8.RuneCountInString(t)
	min := 4
	if zh {
		min = 2
	}
	if n < min || n > 120 {
		return "", false
	}
	if !zh {
		r, size := utf8.DecodeRuneInString(t)
		t = string(unicode.ToUpper(r)) + t[size:]
	}
	return t, true
}
