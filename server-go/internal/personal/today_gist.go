package personal

// A Today row's line is meant to read as one written sentence, not a slice
// of whatever the run said first: a lead-in ("今天最值得知道的几条：")
// gives way to the first thing it introduces, a spoken opener ("有条新的：",
// "Heads up:") goes, a correction said on the fly ("昨天...不对，今天")
// keeps only the corrected words, and a trailing "..." or colon is taken
// off. A failed run's error is read into what kind of failure it was and
// how often it was retried, so a client can say it in the reader's
// language instead of showing "[Failed after 3 retries] AI_APICallError…".
// Mirrored by electron/personal/today.ts (gist, readFailure).

import (
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

var (
	gistLeadIn = lazyre.New(`[:：]$`)
	gistFiller = lazyre.New(`^(?i:有(?:一)?[条个件]?新的?(?:消息|邮件|动态|情况)?|新消息|好的|嗯+|收到|简单(?:说|讲)|总结(?:一下)?|汇报(?:一下)?|先说结论|结论|heads[ -]up|quick update|update|fyi|note|ok(?:ay)?|sure|alright)[ \t]*[:：,，][ \t]*`)
	// The words a correction takes back run from the last space or mark to
	// the "...不对，" (at most 8 characters), the marker included.
	gistCorrection = lazyre.New(`[^ \t，,。.、；;：:（(]{0,8}(?:\.{2,}|…+|——?|[，,])[ \t]*(?:不对|哦不|噢不|更正一下|更正|(?i:no wait|i mean))[ \t]*[，,、:：]?[ \t]*`)
	gistDots       = lazyre.New(`\.{3,}`)
	gistSpaces     = lazyre.New(`[ \t]{2,}`)
)

// summaryLines is text's lines with words in them, their markdown taken
// off, past any that only repeat skip; at most n.
func summaryLines(text, skip string, n int) []string {
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		l := jsonx.TrimJS(line)
		if l == "" || mdRule.MatchString(l) || mdTableSplit.MatchString(l) {
			continue
		}
		l = mdLead.ReplaceAllString(l, "")
		l = mdLink.ReplaceAllString(l, "$1")
		l = mdEmphasis.ReplaceAllString(l, "")
		l = strings.Trim(jsonx.TrimJS(collapseJSSpace(l)), "|")
		l = jsonx.TrimJS(l)
		if l == "" || (skip != "" && strings.EqualFold(l, skip)) {
			continue
		}
		if out = append(out, l); len(out) == n {
			break
		}
	}
	return out
}

// Gist is a run's report as one clean line, clipped at the end to max
// UTF-16 units.
func Gist(text, skip string, max int) string {
	lines := summaryLines(text, skip, 2)
	if len(lines) == 0 {
		return ""
	}
	l := lines[0]
	if gistLeadIn.MatchString(l) && len(lines) > 1 {
		l = lines[1]
	}
	return Clip(tidyGist(l), max)
}

func tidyGist(l string) string {
	for range 2 {
		rest := gistFiller.ReplaceAllString(l, "")
		if rest == l || jsonx.TrimJS(rest) == "" {
			break
		}
		l = rest
	}
	l = gistCorrection.ReplaceAllString(l, "")
	l = gistDots.ReplaceAllString(l, "…")
	l = gistSpaces.ReplaceAllString(l, " ")
	l = strings.TrimRightFunc(l, func(r rune) bool { return jsonx.IsJSSpace(r) || strings.ContainsRune("…:：,，;；、", r) })
	l = jsonx.TrimJS(l)
	// A space left before CJK punctuation, where the correction was cut.
	return strings.NewReplacer(" ，", "，", " 。", "。").Replace(l)
}

var (
	failRetries  = lazyre.New(`^\[Failed after (\d+) retries\][ \t]*`)
	failAttempts = lazyre.New(`(?i)(?:AI_RetryError:[ \t]*)?Failed after (\d+) attempts(?: with non-retryable error)?[.:]?[ \t]*(?:Last error:[ \t]*)?`)
	failErrName  = lazyre.New(`^(?:AI_[A-Za-z]+|[A-Z][A-Za-z]*Error):[ \t]*`)
	failKinds    = []struct {
		kind string
		re   *lazyre.Regexp
	}{
		{"quota", lazyre.New(`(?i)quota|insufficient[_ ]|billing|credit balance|exceeded your current`)},
		{"rateLimit", lazyre.New(`(?i)\b429\b|rate.?limit|too many requests|throttl`)},
		{"auth", lazyre.New(`(?i)\b40[13]\b|unauthori[sz]ed|forbidden|authenticat|invalid.{0,12}(?:api.?key|token)|(?:api.?key|token).{0,12}(?:invalid|expired)`)},
		{"network", lazyre.New(`(?i)timed? ?out|ETIMEDOUT|ECONNRESET|ECONNREFUSED|ENOTFOUND|EAI_AGAIN|fetch failed|network|socket hang up|getaddrinfo`)},
		{"overloaded", lazyre.New(`(?i)overloaded|\b50[0234]\b|server.?error|service unavailable|bad gateway|capacity|busy`)},
	}
)

// ReadFailure reads a failed run's error: what kind of failure it was
// (quota, rateLimit, auth, network, overloaded; "" when it can't tell), how
// often it was retried, and its own words without the retry wrappers.
func ReadFailure(e string) (kind string, retries int, reason string) {
	l := FirstLine(e, 1000)
	first := l
	if m := failRetries.FindStringSubmatch(l); m != nil {
		retries, _ = strconv.Atoi(m[1])
		l = l[len(m[0]):]
	}
	if m := failAttempts.FindStringSubmatchIndex(l); m != nil {
		if retries == 0 {
			retries, _ = strconv.Atoi(l[m[2]:m[3]])
		}
		l = l[m[1]:]
	}
	for {
		rest := failErrName.ReplaceAllString(l, "")
		if rest == l {
			break
		}
		l = rest
	}
	for _, k := range failKinds {
		if k.re.MatchString(first) {
			kind = k.kind
			break
		}
	}
	return kind, retries, jsonx.TrimJS(l)
}
