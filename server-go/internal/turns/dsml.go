package turns

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/hermes"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// DeepSeek & Qwen tool calls leaked as plain text, recovered as real calls.
//
// 1. DeepSeek V4 DSML ("DeepSeek Markup Language"):
//
//	<｜DSML｜ calls>
//	<｜DSML｜ invoke name="Bash">
//	<｜DSML｜ parameter name="command" string="true">ls</｜DSML｜ parameter>
//	</｜DSML｜ invoke>
//	</｜DSML｜ calls>
//
//    Includes double full-width bars (`<｜｜DSML｜｜ calls>`), ASCII bars with
//    spaces (`< | DSML | calls>`), full-width angle brackets (`＜｜DSML｜ calls＞`),
//    and single- or double-quoted attributes.
//
// 2. DeepSeek V3/R1 raw special tokens (vLLM / SGLang / Ollama leaks):
//
//	<｜tool▁calls▁begin｜><｜tool▁call▁begin｜>function<｜tool▁sep｜>Bash
//	```json
//	{"command":"ls"}
//	```<｜tool▁call▁end｜><｜tool▁calls▁end｜>
//
// 3. Qwen `<tool_call>` blocks (full-width brackets supported):
//    - Qwen3-Coder XML:
//	<tool_call>
//	<function=Bash>
//	<parameter=command>
//	ls
//	</parameter>
//	</function>
//	</tool_call>
//    - Qwen2.5/Qwen3 JSON (disabled when wrapping hermesToolMiddleware so
//      hermes retains exact ownership of its own `<tool_call>` JSON):
//	<tool_call>{"name": "Bash", "arguments": {"command": "ls"}}</tool_call>
//
// 4. A generative-UI tool written as a tag of its own name, its input in
//    the attributes or the body (Discord: WuSix):
//	<barChart title="Sales" description="Q3" data=[{"label":"a","value":1}] />
//	<pieChart>{"title": "…", "description": "…", "data": […]}</pieChart>
//	<widgetRenderer title="…" description="…">…html…</widgetRenderer>
//
// Text that only starts like markup is released unchanged, and so is a block
// whose calls name no declared tool of the call (a model quoting markup in
// prose is not calling a tool).

const (
	dsmlBars  = `[|｜]`
	dsmlOpen  = `[<＜]`
	dsmlClose = `[>＞]`
	dsTokSep  = `[▁_]`
)

// dsmlTag builds a tag pattern: < [/] bars DSML bars <name>.
func dsmlTag(closing bool, name string) string {
	slash := ``
	if closing {
		slash = `/\s*`
	}
	return dsmlOpen + `\s*` + slash + dsmlBars + `[|｜\s]*DSML[|｜\s]*` + dsmlBars + `\s*` + name
}

var (
	dsmlCallsCloseRE = lazyre.New(dsmlTag(true, `(?:function_)?calls`) + `\s*` + dsmlClose)
	dsmlInvokeRE     = lazyre.New(`(?s)` + dsmlTag(false, `invoke`) + `\s+name\s*=\s*(?:"([^"]*)"|'([^']*)')\s*` + dsmlClose + `(.*?)` + dsmlTag(true, `invoke`) + `\s*` + dsmlClose)
	dsmlParamRE      = lazyre.New(`(?s)` + dsmlTag(false, `parameter`) + `\s+name\s*=\s*(?:"([^"]*)"|'([^']*)')([^>＞]*)` + dsmlClose + `(.*?)` + dsmlTag(true, `parameter`) + `\s*` + dsmlClose)
	dsmlStringAttrRE = lazyre.New(`string\s*=\s*["'](true|false)["']`)

	dsTokenCallsEndRE = lazyre.New(dsmlOpen + `\s*` + dsmlBars + `\s*tool` + dsTokSep + `calls` + dsTokSep + `end\s*` + dsmlBars + `\s*` + dsmlClose)
	dsTokenCallEndRE  = lazyre.New(dsmlOpen + `\s*` + dsmlBars + `\s*tool` + dsTokSep + `call` + dsTokSep + `end\s*` + dsmlBars + `\s*` + dsmlClose)
	dsTokenCallRE     = lazyre.New(`(?s)` + dsmlOpen + `\s*` + dsmlBars + `\s*tool` + dsTokSep + `call` + dsTokSep + `begin\s*` + dsmlBars + `\s*` + dsmlClose + `\s*(?:function\s*)?` + dsmlOpen + `\s*` + dsmlBars + `\s*tool` + dsTokSep + `sep\s*` + dsmlBars + `\s*` + dsmlClose + `\s*([^\s<＜` + "`" + `]+)(.*?)` + dsmlOpen + `\s*` + dsmlBars + `\s*tool` + dsTokSep + `call` + dsTokSep + `end\s*` + dsmlBars + `\s*` + dsmlClose)

	qwenToolCallOpenRE     = lazyre.New(`(?i)^` + dsmlOpen + `\s*tool_call\s*` + dsmlClose)
	qwenToolCallCloseRE    = lazyre.New(`(?i)` + dsmlOpen + `\s*/\s*tool_call\s*` + dsmlClose)
	qwenToolCallCloseEndRE = lazyre.New(`(?i)` + dsmlOpen + `\s*/\s*tool_call\s*` + dsmlClose + `$`)
	// <tool_call name="Bash" arguments={…}></tool_call>: the call in the tag's attributes.
	toolCallAttrOpenRE = lazyre.New(`(?i)^` + dsmlOpen + `\s*tool_call\s+name\s*=`)
	// A </tool_call> left over after a recovered call (models often close twice).
	orphanToolCallCloseRE = lazyre.New(`(?i)^\s*` + dsmlOpen + `\s*/\s*tool_call\s*` + dsmlClose)
	qwenFuncRE            = lazyre.New(`(?is)` + dsmlOpen + `\s*function(?:\s*=\s*([^>＞\s]+)|\s+name\s*=\s*(?:"([^"]*)"|'([^']*)'))\s*` + dsmlClose + `(.*?)` + dsmlOpen + `\s*/\s*function\s*` + dsmlClose)
	qwenParamRE           = lazyre.New(`(?is)` + dsmlOpen + `\s*parameter(?:\s*=\s*([^>＞\s]+)|\s+name\s*=\s*(?:"([^"]*)"|'([^']*)'))\s*` + dsmlClose + `(.*?)` + dsmlOpen + `\s*/\s*parameter\s*` + dsmlClose)
	qwenParamOpenRE       = lazyre.New(`(?i)^` + dsmlOpen + `\s*parameter(?:\s*=|\s+name\s*=)`)
	qwenParamCloseRE      = lazyre.New(`(?i)` + dsmlOpen + `\s*/\s*parameter\s*` + dsmlClose)

	genUITagOpenRE = lazyre.New(`^` + dsmlOpen + `\s*(` + strings.Join(genUITagNames, "|") + `)(?:\s+[A-Za-z_][\w-]*\s*=|\s*` + dsmlClose + `)`)
)

// genUITagNames are the tools a model may write as a tag of their name.
var genUITagNames = []string{"barChart", "pieChart", "widgetRenderer"}

func genUITagCloseRE(name string, anchored bool) *lazyre.Regexp {
	a := ``
	if anchored {
		a = `^\s*`
	}
	return lazyre.New(a + dsmlOpen + `\s*/\s*` + name + `\s*` + dsmlClose)
}

// dsmlOpenerMax bounds how long a partial opener is held back.
const dsmlOpenerMax = 64

var (
	dsmlKeywords    = []string{"calls", "function_calls", "invoke"}
	dsTokenKeywords = []string{"tool_calls_begin", "tool_call_begin"}
)

type leakedBlockKind int

const (
	blockNone leakedBlockKind = iota
	blockDSML
	blockDSTokenCalls
	blockDSTokenCall
	blockToolCall
	blockGenUITag
)

func isDSMLBar(r rune) bool   { return r == '|' || r == '｜' }
func isDSMLSpace(r rune) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\r' }
func isDSMLClose(r rune) bool { return r == '>' || r == '＞' }

func isLeakedProtoKey(k string) bool {
	return k == "__proto__" || k == "constructor" || k == "prototype"
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

// dsmlOpener reads s (which starts with '<' or '＜') as a DSML block opener:
// full=true with n = the opener's length when it is one, partial=true when s
// is too short to tell yet, both false when it is not DSML.
func dsmlOpener(s string) (n int, full, partial bool) {
	return matchDSMLOnlyOpener([]rune(s))
}

func matchDSMLOnlyOpener(rs []rune) (n int, full, partial bool) {
	i := 1 // past '<'
	for i < len(rs) && isDSMLSpace(rs[i]) {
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
		return 0, false, len(rs) < dsmlOpenerMax
	}
	if bars == 0 {
		return 0, false, false
	}
	for _, c := range "DSML" {
		if i == len(rs) {
			return 0, false, true
		}
		if rs[i] != c {
			return 0, false, false
		}
		i++
	}
	bars = 0
	for i < len(rs) && (isDSMLBar(rs[i]) || isDSMLSpace(rs[i])) {
		if isDSMLBar(rs[i]) {
			bars++
		}
		i++
	}
	if i == len(rs) {
		return 0, false, true
	}
	if bars == 0 {
		return 0, false, false
	}
	rest := string(rs[i:])
	for _, kw := range dsmlKeywords {
		if strings.HasPrefix(rest, kw) {
			return len(string(rs[:i])) + len(kw), true, false
		}
	}
	for _, kw := range dsmlKeywords {
		if strings.HasPrefix(kw, rest) {
			return 0, false, true
		}
	}
	return 0, false, false
}

func matchDSTokenOpener(rs []rune) (kind leakedBlockKind, full, partial bool) {
	i := 1
	for i < len(rs) && isDSMLSpace(rs[i]) {
		i++
	}
	if i == len(rs) {
		return blockNone, false, len(rs) < dsmlOpenerMax
	}
	if !isDSMLBar(rs[i]) {
		return blockNone, false, false
	}
	i++
	for i < len(rs) && isDSMLSpace(rs[i]) {
		i++
	}
	if i == len(rs) {
		return blockNone, false, len(rs) < dsmlOpenerMax
	}
	var sb strings.Builder
	for i < len(rs) && !isDSMLBar(rs[i]) && !isDSMLSpace(rs[i]) && sb.Len() < 24 {
		if rs[i] == '▁' {
			sb.WriteByte('_')
		} else {
			sb.WriteRune(rs[i])
		}
		i++
	}
	norm := sb.String()
	exact := ""
	for _, kw := range dsTokenKeywords {
		if norm == kw {
			exact = kw
			break
		}
	}
	if exact == "" {
		if i == len(rs) {
			for _, kw := range dsTokenKeywords {
				if strings.HasPrefix(kw, norm) {
					return blockNone, false, len(rs) < dsmlOpenerMax
				}
			}
		}
		return blockNone, false, false
	}
	for i < len(rs) && isDSMLSpace(rs[i]) {
		i++
	}
	if i == len(rs) {
		return blockNone, false, len(rs) < dsmlOpenerMax
	}
	if !isDSMLBar(rs[i]) {
		return blockNone, false, false
	}
	i++
	for i < len(rs) && isDSMLSpace(rs[i]) {
		i++
	}
	if i == len(rs) {
		return blockNone, false, len(rs) < dsmlOpenerMax
	}
	if !isDSMLClose(rs[i]) {
		return blockNone, false, false
	}
	if exact == "tool_calls_begin" {
		return blockDSTokenCalls, true, false
	}
	return blockDSTokenCall, true, false
}

func matchToolCallOpener(rs []rune) (full, partial bool) {
	i := 1
	for i < len(rs) && isDSMLSpace(rs[i]) {
		i++
	}
	if i == len(rs) {
		return false, len(rs) < dsmlOpenerMax
	}
	const target = "tool_call"
	for k := 0; k < len(target); k++ {
		if i == len(rs) {
			return false, len(rs) < dsmlOpenerMax
		}
		r := rs[i]
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		if r != rune(target[k]) {
			return false, false
		}
		i++
	}
	spaced := false
	for i < len(rs) && isDSMLSpace(rs[i]) {
		i++
		spaced = true
	}
	if i == len(rs) {
		return false, len(rs) < dsmlOpenerMax
	}
	if isDSMLClose(rs[i]) {
		return true, false
	}
	if !spaced {
		return false, false
	}
	// <tool_call name=…: the attribute form.
	for _, c := range "name" {
		if i == len(rs) {
			return false, len(rs) < dsmlOpenerMax
		}
		if rs[i] != c {
			return false, false
		}
		i++
	}
	for i < len(rs) && isDSMLSpace(rs[i]) {
		i++
	}
	if i == len(rs) {
		return false, len(rs) < dsmlOpenerMax
	}
	return rs[i] == '=', false
}

// matchGenUITagOpener: `<barChart attr=` or `<barChart>`.
func matchGenUITagOpener(rs []rune) (full, partial bool) {
	if genUITagOpenRE.MatchString(string(rs)) {
		return true, false
	}
	if len(rs) >= dsmlOpenerMax {
		return false, false
	}
	i := 1
	for i < len(rs) && isDSMLSpace(rs[i]) {
		i++
	}
	for _, name := range genUITagNames {
		j, k := i, 0
		for k < len(name) && j < len(rs) && rs[j] == rune(name[k]) {
			j++
			k++
		}
		if j == len(rs) {
			if k > 0 || i == len(rs) {
				return false, true
			}
			continue
		}
		if k < len(name) {
			continue
		}
		// The name; then an attribute up to its `=`, or nothing yet.
		if !isDSMLSpace(rs[j]) {
			continue
		}
		for j < len(rs) && isDSMLSpace(rs[j]) {
			j++
		}
		for j < len(rs) && (rs[j] == '_' || rs[j] == '-' || unicode.IsLetter(rs[j]) || unicode.IsDigit(rs[j])) {
			j++
		}
		for j < len(rs) && isDSMLSpace(rs[j]) {
			j++
		}
		if j == len(rs) {
			return false, true
		}
	}
	return false, false
}

// toolCallAttrTagEnd is the offset just past the `>` of the opening tag of
// `<tool_call name=… arguments={…}>`, stepping over quoted values and JSON
// (whose strings may hold `>`); -1 while the tag is still open.
func toolCallAttrTagEnd(block string) (end int, selfClosed bool) {
	depth := 0
	var quote rune
	escaped := false
	var prev rune
	for i, r := range block {
		if i == 0 {
			prev = r
			continue
		}
		switch {
		case escaped:
			escaped = false
		case quote != 0:
			if r == '\\' {
				escaped = true
			} else if r == quote {
				quote = 0
			}
		case r == '"' || (r == '\'' && depth == 0):
			quote = r
		case r == '{' || r == '[':
			depth++
		case r == '}' || r == ']':
			if depth > 0 {
				depth--
			}
		case depth == 0 && isDSMLClose(r):
			return i + utf8.RuneLen(r), prev == '/'
		}
		if !isDSMLSpace(r) {
			prev = r
		}
	}
	return -1, false
}

// toolCallAttrs reads the attributes of a `<tool_call …>` tag; a quoted
// value is unescaped, a {…} or […] value is kept as written.
func toolCallAttrs(tag string) map[string]string {
	out := map[string]string{}
	for _, kv := range toolCallAttrPairs(tag) {
		out[kv[0]] = kv[1]
	}
	return out
}

// toolCallAttrPairs is toolCallAttrs in the order written.
func toolCallAttrPairs(tag string) [][2]string {
	var out [][2]string
	rs := []rune(tag)
	i := 1
	for i < len(rs) && (isDSMLSpace(rs[i]) || rs[i] == '/') {
		i++
	}
	for i < len(rs) && !isDSMLSpace(rs[i]) && !isDSMLClose(rs[i]) {
		i++ // tool_call
	}
	for i < len(rs) {
		for i < len(rs) && isDSMLSpace(rs[i]) {
			i++
		}
		if i == len(rs) || isDSMLClose(rs[i]) || rs[i] == '/' {
			break
		}
		k := i
		for i < len(rs) && rs[i] != '=' && !isDSMLSpace(rs[i]) && !isDSMLClose(rs[i]) {
			i++
		}
		key := strings.ToLower(string(rs[k:i]))
		for i < len(rs) && isDSMLSpace(rs[i]) {
			i++
		}
		if i == len(rs) || rs[i] != '=' {
			if key == "" {
				i++
			}
			continue
		}
		i++
		for i < len(rs) && isDSMLSpace(rs[i]) {
			i++
		}
		if i == len(rs) {
			break
		}
		v := i
		switch q := rs[i]; {
		case q == '"' || q == '\'':
			i++
			for i < len(rs) && rs[i] != q {
				if rs[i] == '\\' {
					i++
				}
				i++
			}
			raw := string(rs[v+1 : min(i, len(rs))])
			if q == '"' {
				var un string
				if json.Unmarshal([]byte(`"`+raw+`"`), &un) == nil {
					raw = un
				}
			}
			out = append(out, [2]string{key, raw})
			i++
		case q == '{' || q == '[':
			depth := 0
			inStr, esc := false, false
			for ; i < len(rs); i++ {
				c := rs[i]
				if inStr {
					if esc {
						esc = false
					} else if c == '\\' {
						esc = true
					} else if c == '"' {
						inStr = false
					}
					continue
				}
				if c == '"' {
					inStr = true
				} else if c == '{' || c == '[' {
					depth++
				} else if c == '}' || c == ']' {
					depth--
					if depth == 0 {
						i++
						break
					}
				}
			}
			out = append(out, [2]string{key, string(rs[v:i])})
		default:
			for i < len(rs) && !isDSMLSpace(rs[i]) && !isDSMLClose(rs[i]) {
				i++
			}
			out = append(out, [2]string{key, strings.TrimSuffix(string(rs[v:i]), "/")})
		}
	}
	return out
}

// orphanToolCallClose is how many leading bytes of s are a stray
// </tool_call> (with the space before it) to drop after a recovered call;
// partial when s could still become one.
func orphanToolCallClose(s string) (n int, partial bool) {
	if loc := orphanToolCallCloseRE.FindStringIndex(s); loc != nil {
		return loc[1], false
	}
	t := strings.TrimLeft(s, " \t\r\n")
	if t == "" {
		return 0, false
	}
	norm := strings.NewReplacer("＜", "<", " ", "", "\t", "").Replace(strings.ToLower(t))
	return 0, len(norm) < len("</tool_call>") && strings.HasPrefix("</tool_call>", norm)
}

func matchAnyLeakedOpener(s string) (kind leakedBlockKind, full, partial bool) {
	rs := []rune(s)
	if _, f, p := matchDSMLOnlyOpener(rs); f {
		return blockDSML, true, false
	} else if p {
		partial = true
	}
	if k, f, p := matchDSTokenOpener(rs); f {
		return k, true, false
	} else if p {
		partial = true
	}
	if f, p := matchToolCallOpener(rs); f {
		return blockToolCall, true, false
	} else if p {
		partial = true
	}
	if f, p := matchGenUITagOpener(rs); f {
		return blockGenUITag, true, false
	} else if p {
		partial = true
	}
	return blockNone, false, partial
}

func scanAnyLeakedOpener(s string) (start int, kind leakedBlockKind, full bool) {
	for off := 0; off < len(s); {
		j := strings.IndexAny(s[off:], "<＜")
		if j < 0 {
			return -1, blockNone, false
		}
		at := off + j
		k, f, p := matchAnyLeakedOpener(s[at:])
		if f {
			return at, k, true
		}
		if p {
			return at, blockNone, false
		}
		_, size := utf8.DecodeRuneInString(s[at:])
		off = at + size
	}
	return -1, blockNone, false
}

// dsmlScan finds the first DSML opener in s. start is its byte offset and
// full says it is a whole opener; with full=false, start is where a possible
// (still partial) opener begins, or -1 when s holds none.
func dsmlScan(s string) (start int, full bool) {
	for off := 0; off < len(s); {
		j := strings.IndexAny(s[off:], "<＜")
		if j < 0 {
			return -1, false
		}
		at := off + j
		_, f, p := dsmlOpener(s[at:])
		if f {
			return at, true
		}
		if p {
			return at, false
		}
		_, size := utf8.DecodeRuneInString(s[at:])
		off = at + size
	}
	return -1, false
}

// dsmlCall is one parsed invoke.
type dsmlCall struct {
	Name  string
	Input string // JSON object text
}

// dsmlKnown says whether a tool name is one the call declared; nil takes any.
type dsmlKnown func(name string) bool

func parseLeakedJSONSafe(raw string) (any, bool) {
	body := stripMarkdownFence(strings.TrimSpace(raw))
	if body == "" {
		return nil, false
	}
	if v, err := jsjson.DecodeString(body); err == nil {
		if hasProtoKeyDeep(v) {
			return nil, false
		}
		return v, true
	}
	if !strings.HasPrefix(body, "{") && !strings.HasPrefix(body, "[") {
		return nil, false
	}
	if strings.HasPrefix(body, "{") {
		if o := tryParseRelaxedObject(body); o != nil {
			return o, true
		}
		return nil, false
	}
	escaped := escapeControlCharsInStrings(body)
	if v, sawProto, err := hermes.ParseRelaxedJSON(escaped); err == nil && !sawProto {
		return v, true
	}
	return nil, false
}

func stripOuterSingleNewlines(s string) string {
	if strings.HasPrefix(s, "\r\n") {
		s = s[2:]
	} else if strings.HasPrefix(s, "\n") {
		s = s[1:]
	}
	if strings.HasSuffix(s, "\r\n") {
		s = s[:len(s)-2]
	} else if strings.HasSuffix(s, "\n") {
		s = s[:len(s)-1]
	}
	return s
}

func findToolCallCloseEnd(block string) int {
	if toolCallAttrOpenRE.MatchString(block) {
		tagEnd, self := toolCallAttrTagEnd(block)
		if tagEnd < 0 {
			return -1
		}
		if self {
			return tagEnd
		}
		rest := block[tagEnd:]
		attrs := toolCallAttrs(block[:tagEnd])
		_, hasArgs := attrs["arguments"]
		if _, p := attrs["parameters"]; !hasArgs && !p {
			// The arguments are the tag's body.
			if loc := qwenToolCallCloseRE.FindStringIndex(rest); loc != nil {
				return tagEnd + loc[1]
			}
			return -1
		}
		if n, partial := orphanToolCallClose(rest); n > 0 {
			return tagEnd + n
		} else if partial || strings.TrimSpace(rest) == "" {
			return -1
		}
		return tagEnd
	}
	bodyStart := 0
	if loc := qwenToolCallOpenRE.FindStringIndex(block); loc != nil {
		bodyStart = loc[1]
	}
	i := bodyStart
	for i < len(block) {
		r, sz := utf8.DecodeRuneInString(block[i:])
		if !isDSMLSpace(r) {
			break
		}
		i += sz
	}
	if i >= len(block) {
		return -1
	}
	first, _ := utf8.DecodeRuneInString(block[i:])
	if first == '{' || first == '[' {
		inStr := false
		escaped := false
		for i < len(block) {
			r, sz := utf8.DecodeRuneInString(block[i:])
			if inStr {
				if escaped {
					escaped = false
				} else if r == '\\' {
					escaped = true
				} else if r == '"' {
					inStr = false
				}
				i += sz
				continue
			}
			if r == '"' {
				inStr = true
			} else if r == '<' || r == '＜' {
				if loc := qwenToolCallCloseRE.FindStringIndex(block[i:]); loc != nil && loc[0] == 0 {
					return i + loc[1]
				}
			}
			i += sz
		}
		return -1
	}
	if first == '<' || first == '＜' {
		for i < len(block) {
			r, sz := utf8.DecodeRuneInString(block[i:])
			if r != '<' && r != '＜' {
				i += sz
				continue
			}
			tail := block[i:]
			if qwenParamOpenRE.MatchString(tail) {
				pm := qwenParamCloseRE.FindStringIndex(tail)
				if pm == nil {
					return -1
				}
				i += pm[1]
				continue
			}
			if cm := qwenToolCallCloseRE.FindStringIndex(tail); cm != nil && cm[0] == 0 {
				return i + cm[1]
			}
			i += sz
		}
		return -1
	}
	if loc := qwenToolCallCloseRE.FindStringIndex(block[bodyStart:]); loc != nil {
		return bodyStart + loc[1]
	}
	return -1
}

func findLeakedBlockCloseEnd(kind leakedBlockKind, block string) int {
	switch kind {
	case blockDSML:
		if loc := dsmlCallsCloseRE.FindStringIndex(block); loc != nil {
			return loc[1]
		}
	case blockDSTokenCalls:
		if loc := dsTokenCallsEndRE.FindStringIndex(block); loc != nil {
			return loc[1]
		}
	case blockDSTokenCall:
		if loc := dsTokenCallEndRE.FindStringIndex(block); loc != nil {
			return loc[1]
		}
	case blockToolCall:
		return findToolCallCloseEnd(block)
	case blockGenUITag:
		return findGenUITagEnd(block)
	}
	return -1
}

// genUITagBodyIsInput: the tag has no attributes, or is a widgetRenderer
// without an html one, so its body is part of the input.
func genUITagBodyIsInput(name string, attrs map[string]string) bool {
	if len(attrs) == 0 {
		return true
	}
	_, hasHTML := attrs["html"]
	return name == "widgetRenderer" && !hasHTML
}

func findGenUITagEnd(block string) int {
	m := genUITagOpenRE.FindStringSubmatch(block)
	if m == nil {
		return -1
	}
	name := m[1]
	tagEnd, self := toolCallAttrTagEnd(block)
	if tagEnd < 0 {
		return -1
	}
	if self {
		return tagEnd
	}
	rest := block[tagEnd:]
	if genUITagBodyIsInput(name, toolCallAttrs(block[:tagEnd])) {
		if loc := genUITagCloseRE(name, false).FindStringIndex(rest); loc != nil {
			return tagEnd + loc[1]
		}
		return -1
	}
	if loc := genUITagCloseRE(name, true).FindStringIndex(rest); loc != nil {
		return tagEnd + loc[1]
	}
	t := strings.TrimLeft(rest, " \t\r\n")
	norm := strings.NewReplacer("＜", "<", "＞", ">", " ", "", "\t", "").Replace(t)
	if t == "" || strings.HasPrefix("</"+name+">", norm) {
		return -1 // its close may still come
	}
	return tagEnd
}

// parseGenUITagBlock reads `<barChart title="…" data=[…] />` and its kin.
func parseGenUITagBlock(block string, known dsmlKnown) []dsmlCall {
	m := genUITagOpenRE.FindStringSubmatch(block)
	if m == nil {
		return nil
	}
	name := m[1]
	if known != nil && !known(name) {
		return nil
	}
	tagEnd, self := toolCallAttrTagEnd(block)
	if tagEnd < 0 {
		return nil
	}
	attrs := toolCallAttrs(block[:tagEnd])
	body := ""
	if !self {
		body = block[tagEnd:]
		if loc := genUITagCloseRE(name, false).FindStringIndex(body); loc != nil {
			body = body[:loc[0]]
		} else {
			body = ""
		}
	}
	// No attributes: the body is the input's JSON; one arguments= is too.
	raw, wrapped := body, len(attrs) == 0
	for _, k := range []string{"arguments", "parameters"} {
		if v, ok := attrs[k]; ok && len(attrs) == 1 {
			raw, wrapped = v, true
		}
	}
	if wrapped {
		parsed, ok := parseLeakedJSONSafe(raw)
		obj, isObj := parsed.(*jsjson.Object)
		if !ok || !isObj || hasProtoKeyDeep(parsed) {
			return nil
		}
		return []dsmlCall{{Name: name, Input: jsjson.MarshalString(obj)}}
	}
	args := jsjson.NewObject()
	for _, kv := range toolCallAttrPairs(block[:tagEnd]) {
		k, raw := kv[0], kv[1]
		if isLeakedProtoKey(k) {
			return nil
		}
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
			v, ok := parseLeakedJSONSafe(t)
			if !ok || hasProtoKeyDeep(v) {
				return nil
			}
			args.Set(k, v)
			continue
		}
		args.Set(k, raw)
	}
	if genUITagBodyIsInput(name, attrs) && strings.TrimSpace(body) != "" {
		args.Set("html", stripOuterSingleNewlines(body))
	}
	return []dsmlCall{{Name: name, Input: jsjson.MarshalString(args)}}
}

// unwrapDSMLParams drops a parameter that only wraps the others
// (<parameter name="arguments"><parameter name="command">…), which the
// lazy match would otherwise end at the first inner close.
func unwrapDSMLParams(body string) string {
	for {
		loc := dsmlWrapperParamRE.FindStringSubmatchIndex(body)
		if loc == nil {
			return body
		}
		body = body[:loc[2]] + body[loc[3]:]
	}
}

var dsmlWrapperParamRE = lazyre.New(`(` + dsmlTag(false, `parameter`) + `\s+name\s*=\s*(?:"[^"]*"|'[^']*')[^>＞]*` + dsmlClose + `\s*)` + dsmlTag(false, `parameter`))

// parseDSMLCalls reads every complete DSML invoke in block that names a known tool.
func parseDSMLCalls(block string, known dsmlKnown) []dsmlCall {
	var calls []dsmlCall
	for _, m := range dsmlInvokeRE.FindAllStringSubmatch(block, -1) {
		name := strings.TrimSpace(firstNonEmpty(m[1], m[2]))
		if name == "" || (known != nil && !known(name)) {
			continue
		}
		args := map[string]any{}
		var order []string
		sawProto := false
		for _, pm := range dsmlParamRE.FindAllStringSubmatch(unwrapDSMLParams(m[3]), -1) {
			pname := strings.TrimSpace(firstNonEmpty(pm[1], pm[2]))
			if pname == "" {
				continue
			}
			if isLeakedProtoKey(pname) {
				sawProto = true
				break
			}
			raw := pm[4]
			isString := true
			if sm := dsmlStringAttrRE.FindStringSubmatch(pm[3]); sm != nil {
				isString = sm[1] == "true"
			}
			var v any = raw
			if !isString {
				var parsed any
				if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &parsed); err == nil {
					if !hasProtoKeyDeep(parsed) {
						v = parsed
					}
				} else if rparsed, ok := parseLeakedJSONSafe(raw); ok {
					v = rparsed
				}
			}
			if _, seen := args[pname]; !seen {
				order = append(order, pname)
			}
			args[pname] = v
		}
		if sawProto {
			continue
		}
		// A model that leaked the OpenAI shape writes the whole argument
		// object as one parameter called "arguments".
		if len(order) == 1 && order[0] == "arguments" {
			switch obj := args["arguments"].(type) {
			case map[string]any:
				args = obj
				order = nil
			case *jsjson.Object:
				calls = append(calls, dsmlCall{Name: name, Input: jsjson.MarshalString(obj)})
				continue
			}
		}
		input, err := marshalOrdered(args, order)
		if err != nil {
			continue
		}
		calls = append(calls, dsmlCall{Name: name, Input: input})
	}
	return calls
}

func parseDSTokenCalls(block string, known dsmlKnown) []dsmlCall {
	var calls []dsmlCall
	for _, m := range dsTokenCallRE.FindAllStringSubmatch(block, -1) {
		name := strings.TrimSpace(m[1])
		if name == "" || (known != nil && !known(name)) {
			continue
		}
		body := strings.TrimSpace(m[2])
		if body == "" {
			calls = append(calls, dsmlCall{Name: name, Input: "{}"})
			continue
		}
		v, ok := parseLeakedJSONSafe(body)
		if !ok {
			continue
		}
		obj, ok := v.(*jsjson.Object)
		if !ok {
			continue
		}
		calls = append(calls, dsmlCall{Name: name, Input: jsjson.MarshalString(obj)})
	}
	return calls
}

func extractJSONCallObject(entry any, known dsmlKnown) (dsmlCall, bool) {
	obj, ok := entry.(*jsjson.Object)
	if !ok {
		return dsmlCall{}, false
	}
	nameRaw, ok := obj.Get("name")
	if !ok {
		return dsmlCall{}, false
	}
	nameStr, ok := nameRaw.(string)
	if !ok {
		return dsmlCall{}, false
	}
	name := strings.TrimSpace(nameStr)
	if name == "" || (known != nil && !known(name)) {
		return dsmlCall{}, false
	}
	rawArgs, hasArgs := obj.Get("arguments")
	if !hasArgs {
		rawArgs, hasArgs = obj.Get("parameters")
	}
	if !hasArgs || rawArgs == nil {
		return dsmlCall{Name: name, Input: "{}"}, true
	}
	switch a := rawArgs.(type) {
	case string:
		if strings.TrimSpace(a) == "" {
			return dsmlCall{Name: name, Input: "{}"}, true
		}
		parsed, ok := parseLeakedJSONSafe(a)
		if !ok {
			return dsmlCall{}, false
		}
		innerObj, ok := parsed.(*jsjson.Object)
		if !ok {
			return dsmlCall{}, false
		}
		return dsmlCall{Name: name, Input: jsjson.MarshalString(innerObj)}, true
	case *jsjson.Object:
		return dsmlCall{Name: name, Input: jsjson.MarshalString(a)}, true
	default:
		return dsmlCall{}, false
	}
}

func parseToolCallBlock(block string, known dsmlKnown, allowJSON bool) []dsmlCall {
	if toolCallAttrOpenRE.MatchString(block) {
		return parseToolCallAttrBlock(block, known)
	}
	inner := block
	if loc := qwenToolCallOpenRE.FindStringIndex(inner); loc != nil {
		inner = inner[loc[1]:]
	}
	if loc := qwenToolCallCloseEndRE.FindStringIndex(inner); loc != nil {
		inner = inner[:loc[0]]
	}

	// Qwen3-Coder XML format: <function=Name><parameter=k>v</parameter></function>
	var xmlCalls []dsmlCall
	for _, fm := range qwenFuncRE.FindAllStringSubmatch(inner, -1) {
		name := strings.TrimSpace(firstNonEmpty(fm[1], fm[2], fm[3]))
		if name == "" || (known != nil && !known(name)) {
			continue
		}
		args := map[string]any{}
		var order []string
		sawProto := false
		for _, pm := range qwenParamRE.FindAllStringSubmatch(fm[4], -1) {
			pname := strings.TrimSpace(firstNonEmpty(pm[1], pm[2], pm[3]))
			if pname == "" {
				continue
			}
			if isLeakedProtoKey(pname) {
				sawProto = true
				break
			}
			if _, seen := args[pname]; !seen {
				order = append(order, pname)
			}
			args[pname] = stripOuterSingleNewlines(pm[4])
		}
		if sawProto {
			continue
		}
		input, err := marshalOrdered(args, order)
		if err != nil {
			continue
		}
		xmlCalls = append(xmlCalls, dsmlCall{Name: name, Input: input})
	}
	if len(xmlCalls) > 0 {
		return xmlCalls
	}

	if !allowJSON {
		return nil
	}

	// Qwen2.5 / Qwen3 JSON format: {"name": "Bash", "arguments": {...}}
	v, ok := parseLeakedJSONSafe(inner)
	if !ok {
		return nil
	}
	if arr, isArr := v.([]any); isArr {
		var out []dsmlCall
		for _, item := range arr {
			if c, ok := extractJSONCallObject(item, known); ok {
				out = append(out, c)
			}
		}
		return out
	}
	if c, ok := extractJSONCallObject(v, known); ok {
		return []dsmlCall{c}
	}
	return nil
}

// parseToolCallAttrBlock reads `<tool_call name="Bash" arguments={…}></tool_call>`.
func parseToolCallAttrBlock(block string, known dsmlKnown) []dsmlCall {
	tagEnd, _ := toolCallAttrTagEnd(block)
	if tagEnd < 0 {
		tagEnd = len(block)
	}
	attrs := toolCallAttrs(block[:tagEnd])
	name := strings.TrimSpace(attrs["name"])
	if name == "" || (known != nil && !known(name)) {
		return nil
	}
	raw, has := attrs["arguments"]
	if !has {
		raw, has = attrs["parameters"]
	}
	if !has {
		body := block[tagEnd:]
		if loc := qwenToolCallCloseEndRE.FindStringIndex(body); loc != nil {
			body = body[:loc[0]]
		}
		raw = body
	}
	if strings.TrimSpace(raw) == "" {
		return []dsmlCall{{Name: name, Input: "{}"}}
	}
	parsed, ok := parseLeakedJSONSafe(raw)
	if !ok {
		return nil
	}
	obj, ok := parsed.(*jsjson.Object)
	if !ok || hasProtoKeyDeep(parsed) {
		return nil
	}
	return []dsmlCall{{Name: name, Input: jsjson.MarshalString(obj)}}
}

func parseLeakedBlockCalls(kind leakedBlockKind, block string, known dsmlKnown, allowJSON bool) []dsmlCall {
	switch kind {
	case blockDSML:
		return parseDSMLCalls(block, known)
	case blockDSTokenCalls, blockDSTokenCall:
		return parseDSTokenCalls(block, known)
	case blockToolCall:
		return parseToolCallBlock(block, known, allowJSON)
	case blockGenUITag:
		return parseGenUITagBlock(block, known)
	}
	return nil
}

// marshalOrdered keeps the parameters in the order the model wrote them.
func marshalOrdered(args map[string]any, order []string) (string, error) {
	if order == nil {
		return dsmlJSON(args)
	}
	var sb strings.Builder
	sb.WriteByte('{')
	for i, k := range order {
		if i > 0 {
			sb.WriteByte(',')
		}
		kb, _ := dsmlJSON(k)
		var vb string
		if jo, ok := args[k].(*jsjson.Object); ok {
			vb = jsjson.MarshalString(jo)
		} else {
			var err error
			vb, err = dsmlJSON(args[k])
			if err != nil {
				return "", err
			}
		}
		sb.WriteString(kb)
		sb.WriteByte(':')
		sb.WriteString(vb)
	}
	sb.WriteByte('}')
	return sb.String(), nil
}

// dsmlJSON is JSON.stringify: no HTML escaping of <, > and &.
func dsmlJSON(v any) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

var dsmlCallSeq atomic.Uint64

func dsmlToolCallID() string {
	return fmt.Sprintf("call_dsml_%x_%d", time.Now().UnixNano(), dsmlCallSeq.Add(1))
}

func dsmlToolCallParts(c dsmlCall) []provider.StreamPart {
	id := dsmlToolCallID()
	return []provider.StreamPart{
		{Type: provider.StreamToolInputStart, ID: id, ToolName: c.Name},
		{Type: provider.StreamToolInputDelta, ID: id, Delta: c.Input},
		{Type: provider.StreamToolInputEnd, ID: id},
		{Type: provider.StreamToolCall, ToolCallID: id, ToolName: c.Name, Input: c.Input},
	}
}

// splitDSMLText splits a finished text into the text around its leaked
// tool-call blocks and the calls in them. ok=false when it holds no call.
func splitDSMLText(text string, known dsmlKnown) (before, after string, calls []dsmlCall, ok bool) {
	return splitLeakedToolText(text, known, true)
}

func splitLeakedToolText(text string, known dsmlKnown, allowJSON bool) (before, after string, calls []dsmlCall, ok bool) {
	rest := text
	foundFirst := false
	for len(rest) > 0 {
		start, kind, full := scanAnyLeakedOpener(rest)
		if start < 0 || !full || kind == blockNone {
			if foundFirst {
				after += rest
			}
			break
		}
		tail := rest[start:]
		end := len(tail)
		if closeEnd := findLeakedBlockCloseEnd(kind, tail); closeEnd >= 0 {
			end = closeEnd
		}
		parsed := parseLeakedBlockCalls(kind, tail[:end], known, allowJSON)
		if len(parsed) > 0 {
			if !foundFirst {
				before += rest[:start]
				foundFirst = true
			} else if strings.TrimSpace(rest[:start]) != "" {
				after += rest[:start]
			}
			calls = append(calls, parsed...)
			for {
				n, _ := orphanToolCallClose(tail[end:])
				if n == 0 {
					break
				}
				end += n
			}
		} else {
			chunk := rest[:start+end]
			if foundFirst {
				after += chunk
			} else {
				before += chunk
			}
		}
		rest = tail[end:]
	}
	if len(calls) == 0 {
		return text, "", nil, false
	}
	return before, after, calls, true
}

// dsmlTextState is one open text part's state in the stream.
type dsmlTextState struct {
	pending string // released text held back: a possible opener's start
	block   string // a markup block being captured
	kind    leakedBlockKind
	calls   []dsmlCall
}

// dsmlStream converts leaked DeepSeek/Qwen markup in text parts to tool calls.
func dsmlStream(src iter.Seq[provider.StreamPart], known dsmlKnown) iter.Seq[provider.StreamPart] {
	return dsmlStreamOpts(src, known, true)
}

func dsmlStreamOpts(src iter.Seq[provider.StreamPart], known dsmlKnown, allowJSON bool) iter.Seq[provider.StreamPart] {
	return dsmlStreamResolved(src, known, allowJSON, nil, nil)
}

// A DSML or DeepSeek-token call the model broke off (Discord: WuSix): a
// block with no invoke, or one the stream ended inside, used to be released
// as text, so the reply ended in raw markup, no tool ran and the turn ended
// as if done; and the markup, read back as history, taught the model to
// write more of it. Such markup is never prose, so it is dropped and the
// turn's flag (withDSMLBroken) set, for the runner to have the call issued
// again.
type dsmlBrokenKey struct{}

// withDSMLBroken gives a model call a flag the DSML layer sets when it drops
// a broken leaked call.
func withDSMLBroken(ctx context.Context) (context.Context, *atomic.Bool) {
	b := new(atomic.Bool)
	return context.WithValue(ctx, dsmlBrokenKey{}, b), b
}

func dsmlBrokenFlag(ctx context.Context) *atomic.Bool {
	if ctx == nil {
		return nil
	}
	b, _ := ctx.Value(dsmlBrokenKey{}).(*atomic.Bool)
	return b
}

// stripBrokenLeakTail cuts a broken-off call's markup from the end of an
// assistant text read back as history: replies from before dsmlStreamResolved
// dropped it still hold it, and a model shown its own markup writes more of
// it (Discord: WuSix). The stored message is left as it is; a text that would
// be left empty is kept whole.
func stripBrokenLeakTail(s string) string {
	for off := 0; off < len(s); {
		start, kind, full := scanAnyLeakedOpener(s[off:])
		if start < 0 || !full || kind == blockNone {
			return s
		}
		at := off + start
		if end := findLeakedBlockCloseEnd(kind, s[at:]); end >= 0 {
			off = at + end
			continue
		}
		if !dropsBrokenLeak(kind, s[at:]) {
			return s
		}
		if kept := strings.TrimRight(s[:at], " \t\r\n"); kept != "" {
			return kept
		}
		return s
	}
	return s
}

// dropsBrokenLeak: the block is a call's markup broken off, not prose that
// names an opener — past the opener there is a second tag of its kind.
func dropsBrokenLeak(kind leakedBlockKind, block string) bool {
	switch kind {
	case blockDSML:
		return strings.Count(block, "DSML") >= 2
	case blockDSTokenCalls, blockDSTokenCall:
		return strings.Count(block, "｜") >= 4
	}
	return false
}

func dsmlStreamResolved(src iter.Seq[provider.StreamPart], known dsmlKnown, allowJSON bool, canonicalize func(string) string, broken *atomic.Bool) iter.Seq[provider.StreamPart] {
	return func(yield func(provider.StreamPart) bool) {
		states := map[string]*dsmlTextState{}
		converted := 0
		stopped := false
		emit := func(p provider.StreamPart) bool {
			if stopped {
				return false
			}
			if !yield(p) {
				stopped = true
			}
			return !stopped
		}
		text := func(id, s string) bool {
			if s == "" {
				return true
			}
			return emit(provider.StreamPart{Type: provider.StreamTextDelta, ID: id, Delta: s})
		}
		// feed processes released text for id.
		var feed func(id string, st *dsmlTextState, s string, final bool) bool
		feed = func(id string, st *dsmlTextState, s string, final bool) bool {
			if st.kind != blockNone {
				st.block += s
				if closeEnd := findLeakedBlockCloseEnd(st.kind, st.block); closeEnd >= 0 {
					kind := st.kind
					block, rest := st.block[:closeEnd], st.block[closeEnd:]
					st.block, st.kind = "", blockNone
					if calls := parseLeakedBlockCalls(kind, block, known, allowJSON); len(calls) > 0 {
						st.calls = append(st.calls, calls...)
					} else if !text(id, block) {
						return false
					}
					return feed(id, st, rest, final)
				}
				if final {
					kind := st.kind
					block := st.block
					st.block, st.kind = "", blockNone
					if calls := parseLeakedBlockCalls(kind, block, known, allowJSON); len(calls) > 0 {
						st.calls = append(st.calls, calls...)
						return true
					}
					if dropsBrokenLeak(kind, block) {
						if broken != nil {
							broken.Store(true)
						}
						return true
					}
					return text(id, block)
				}
				return true
			}
			buf := st.pending + s
			st.pending = ""
			// G407: closing tags of no open block are dropped.
			b, hold := stripDSMLOrphanClosers(buf, final)
			if hold != "" {
				if !feed(id, st, b, final) {
					return false
				}
				st.pending += hold
				return true
			}
			buf = b
			for len(st.calls) > 0 {
				n, partial := orphanToolCallClose(buf)
				if n > 0 {
					buf = buf[n:]
					continue
				}
				if partial && !final {
					st.pending = buf
					return true
				}
				break
			}
			start, kind, full := scanAnyLeakedOpener(buf)
			switch {
			case start < 0:
				// Text after a recovered block is usually just the newline
				// the model put before its next turn; hold whitespace-only
				// tails back until there is more.
				if len(st.calls) > 0 && strings.TrimSpace(buf) == "" {
					st.pending = buf
					return true
				}
				return text(id, buf)
			case full && kind != blockNone:
				if len(st.calls) == 0 || strings.TrimSpace(buf[:start]) != "" {
					if !text(id, buf[:start]) {
						return false
					}
				}
				st.kind = kind
				return feed(id, st, buf[start:], final)
			default:
				if final {
					return text(id, buf)
				}
				if len(st.calls) == 0 || strings.TrimSpace(buf[:start]) != "" {
					if !text(id, buf[:start]) {
						return false
					}
				}
				st.pending = buf[start:]
				return true
			}
		}
		finishText := func(id string, st *dsmlTextState) bool {
			if !feed(id, st, "", true) {
				return false
			}
			if len(st.calls) == 0 && strings.TrimSpace(st.pending) != "" {
				if !text(id, st.pending) {
					return false
				}
			}
			st.pending = ""
			return true
		}
		emitCalls := func(st *dsmlTextState) bool {
			for _, c := range st.calls {
				if canonicalize != nil {
					c.Name = canonicalize(c.Name)
				}
				for _, p := range dsmlToolCallParts(c) {
					if !emit(p) {
						return false
					}
				}
				converted++
			}
			st.calls = nil
			return true
		}
		for p := range src {
			switch p.Type {
			case provider.StreamTextStart:
				states[p.ID] = &dsmlTextState{}
				if !emit(p) {
					return
				}
			case provider.StreamTextDelta:
				st := states[p.ID]
				if st == nil {
					st = &dsmlTextState{}
					states[p.ID] = st
				}
				if !feed(p.ID, st, p.Delta, false) {
					return
				}
			case provider.StreamTextEnd:
				st := states[p.ID]
				delete(states, p.ID)
				if st != nil {
					if !finishText(p.ID, st) || !emit(p) || !emitCalls(st) {
						return
					}
					continue
				}
				if !emit(p) {
					return
				}
			case provider.StreamFinish:
				for id, st := range states {
					if !finishText(id, st) || !emitCalls(st) {
						return
					}
					delete(states, id)
				}
				if converted > 0 && p.FinishReason != nil && p.FinishReason.Unified != provider.FinishToolCalls {
					fr := *p.FinishReason
					fr.Unified = provider.FinishToolCalls
					p.FinishReason = &fr
				}
				if !emit(p) {
					return
				}
			default:
				if !emit(p) {
					return
				}
			}
		}
		// A stream cut off without finish still releases what it held.
		for id, st := range states {
			if !finishText(id, st) || !emitCalls(st) {
				return
			}
		}
	}
}

// dsmlGenerate is wrapGenerate's half.
func dsmlGenerate(res *provider.GenerateResult, known dsmlKnown) *provider.GenerateResult {
	return dsmlGenerateOpts(res, known, true)
}

func dsmlGenerateOpts(res *provider.GenerateResult, known dsmlKnown, allowJSON bool) *provider.GenerateResult {
	return dsmlGenerateResolved(res, known, allowJSON, nil)
}

func dsmlGenerateResolved(res *provider.GenerateResult, known dsmlKnown, allowJSON bool, canonicalize func(string) string) *provider.GenerateResult {
	var content []provider.Content
	converted := 0
	stripped := false
	for _, part := range res.Content {
		if part.Type != provider.ContentText {
			content = append(content, part)
			continue
		}
		// G407: closing tags of no open block are dropped.
		if t, _ := stripDSMLOrphanClosers(part.Text, true); t != part.Text {
			stripped = true
			if strings.TrimSpace(t) == "" {
				continue
			}
			part.Text = t
		}
		before, after, calls, ok := splitLeakedToolText(part.Text, known, allowJSON)
		if !ok {
			content = append(content, part)
			continue
		}
		after, _ = stripDSMLOrphanClosers(after, true)
		rest := strings.TrimSpace(before + after)
		if rest != "" {
			t := part
			t.Text = strings.TrimSpace(before) + after
			content = append(content, t)
		}
		for _, c := range calls {
			name := c.Name
			if canonicalize != nil {
				name = canonicalize(name)
			}
			content = append(content, provider.Content{Type: provider.StreamToolCall, ToolCallID: dsmlToolCallID(), ToolName: name, Input: c.Input})
			converted++
		}
	}
	if converted == 0 && !stripped {
		return res
	}
	out := *res
	out.Content = content
	if converted > 0 && out.FinishReason.Unified != provider.FinishToolCalls {
		out.FinishReason.Unified = provider.FinishToolCalls
	}
	return &out
}

// withDSMLToolCalls wraps m so DeepSeek/Qwen tool calls leaked as text run as
// tools. Only calls that declare tools are touched: a tool-less call has
// nothing to run, and its text stays exactly as the model wrote it.
func withDSMLToolCalls(m provider.LanguageModel) provider.LanguageModel {
	return withDSMLToolCallsOpts(m, true)
}

func withDSMLToolCallsOpts(m provider.LanguageModel, allowJSON bool) provider.LanguageModel {
	return ai.WrapLanguageModel(ai.WrapLanguageModelOptions{Model: m, Middleware: []ai.LanguageModelMiddleware{{
		WrapGenerate: func(_ context.Context, w ai.WrapCall) (*provider.GenerateResult, error) {
			res, err := w.DoGenerate()
			if err != nil || res == nil || len(w.Params.Tools) == 0 {
				return res, err
			}
			known, canonicalize := dsmlToolResolver(w.Params.Tools)
			return dsmlGenerateResolved(res, known, allowJSON, canonicalize), nil
		},
		WrapStream: func(ctx context.Context, w ai.WrapCall) (*provider.StreamResult, error) {
			res, err := w.DoStream()
			if err != nil || res == nil || len(w.Params.Tools) == 0 {
				return res, err
			}
			known, canonicalize := dsmlToolResolver(w.Params.Tools)
			out := *res
			out.Stream = dsmlStreamResolved(res.Stream, known, allowJSON, canonicalize, dsmlBrokenFlag(ctx))
			return &out, nil
		},
	}}})
}

// dsmlToolResolver returns a predicate matching declared tools (including
// aliases resolved by resolveToolName) and a canonicalizer mapping aliases to
// the declared tool name so streamed UI cards use the real tool type.
func dsmlToolResolver(tools []provider.Tool) (dsmlKnown, func(string) string) {
	names := make(map[string]bool, len(tools))
	nameList := make([]string, 0, len(tools))
	for _, t := range tools {
		if t.Name == "" {
			continue
		}
		names[t.Name] = true
		nameList = append(nameList, t.Name)
	}
	canonicalize := func(name string) string {
		if name == "" || names[name] {
			return name
		}
		if resolved, err := resolveToolName(name, nameList); err == nil && resolved != "" {
			return resolved
		}
		return name
	}
	known := func(name string) bool {
		if name == "" {
			return false
		}
		if names[name] {
			return true
		}
		resolved, err := resolveToolName(name, nameList)
		return err == nil && resolved != ""
	}
	return known, canonicalize
}

// dsmlToolNames is the call's declared tools as a dsmlKnown.
func dsmlToolNames(tools []provider.Tool) dsmlKnown {
	known, _ := dsmlToolResolver(tools)
	return known
}
