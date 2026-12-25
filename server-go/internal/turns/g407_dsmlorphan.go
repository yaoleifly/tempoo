package turns

// G407 (yetone/alma-releases#938): DSML closing tags a model leaves in its
// text with no block open are dropped. Deep into a long conversation,
// DeepSeek through some gateways makes its tool call as a real call and
// still writes the markup's tail as text:
//
//	</｜DSML｜ parameter>
//	</｜DSML｜ invoke>
//	</｜DSML｜ calls>
//
// The recovery here only knew such tags inside a block it had seen open, so
// the tail reached the reply. Now a DSML closing tag (parameter, invoke,
// calls, function_calls) is removed with the whitespace before it wherever
// it comes before the text's first leaked-block opener; tags inside a block
// still close that block. While streaming, a tail that may still become one
// is held back until the next delta tells.
//
// Kill switch ALMA_NODE_DSML_ORPHAN_CLOSERS=1: such tags stay in the text,
// as in Node.

import (
	"os"
	"slices"
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

var (
	dsmlCloserNames   = []string{"parameter", "invoke", "calls", "function_calls"}
	dsmlOrphanCloseRE = lazyre.New(`\s*` + dsmlTag(true, `(?:parameter|invoke|(?:function_)?calls)`) + `\s*` + dsmlClose)
)

func dsmlOrphanClosersOff() bool { return os.Getenv("ALMA_NODE_DSML_ORPHAN_CLOSERS") == "1" }

// stripDSMLOrphanClosers removes the DSML closing tags in s before its first
// leaked-block opener, each with the whitespace before it. hold (only when
// !final) is the tail of s still undecided, cut from out, to go before the
// text that follows: trailing whitespace (a closing tag may follow it), a
// closing tag not yet complete, or an opener not yet complete with the
// whitespace before it.
func stripDSMLOrphanClosers(s string, final bool) (out, hold string) {
	if dsmlOrphanClosersOff() {
		return s, ""
	}
	head, tail := s, ""
	start, kind, full := scanAnyLeakedOpener(s)
	if start >= 0 {
		head, tail = s[:start], s[start:]
	}
	if !final {
		switch {
		case tail != "" && !(full && kind != blockNone):
			j := len(strings.TrimRight(head, dsmlSpaces))
			head, hold, tail = head[:j], head[j:]+tail, ""
		case tail == "":
			if i := strings.LastIndexAny(head, "<＜"); i >= 0 && dsmlCloserPrefix([]rune(head[i:])) {
				head, hold = head[:i], head[i:]
			}
			j := len(strings.TrimRight(head, dsmlSpaces))
			head, hold = head[:j], head[j:]+hold
		}
	}
	if strings.ContainsAny(head, "<＜") {
		head = dsmlOrphanCloseRE.ReplaceAllString(head, "")
	}
	return head + tail, hold
}

const dsmlSpaces = " \t\r\n"

// dsmlCloserPrefix: rs, from its '<', is the start of a DSML closing tag
// not yet complete.
func dsmlCloserPrefix(rs []rune) bool {
	i := 1
	skip := func(f func(rune) bool) {
		for i < len(rs) && f(rs[i]) {
			i++
		}
	}
	skip(isDSMLSpace)
	if i == len(rs) {
		return true
	}
	if rs[i] != '/' {
		return false
	}
	i++
	skip(isDSMLSpace)
	if i == len(rs) {
		return true
	}
	if !isDSMLBar(rs[i]) {
		return false
	}
	skip(func(r rune) bool { return isDSMLBar(r) || isDSMLSpace(r) })
	for _, c := range "DSML" {
		if i == len(rs) {
			return true
		}
		if rs[i] != c {
			return false
		}
		i++
	}
	bars := 0
	for i < len(rs) && (isDSMLBar(rs[i]) || isDSMLSpace(rs[i])) {
		if isDSMLBar(rs[i]) {
			bars++
		}
		i++
	}
	if i == len(rs) {
		return true
	}
	if bars == 0 {
		return false
	}
	j := i
	skip(func(r rune) bool { return r == '_' || r >= 'a' && r <= 'z' })
	name := string(rs[j:i])
	if i == len(rs) {
		return slices.ContainsFunc(dsmlCloserNames, func(kw string) bool { return strings.HasPrefix(kw, name) })
	}
	if !slices.Contains(dsmlCloserNames, name) {
		return false
	}
	skip(isDSMLSpace)
	return i == len(rs)
}
