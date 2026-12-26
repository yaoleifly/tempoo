package recorder

// piiRedactor.ts's redactPII (not aggressive) over OCR text, with the
// user's own rules (config.ocrRedactRules) first.
//
// The patterns are JS regexes; RE2 runs them with the same leftmost-first
// choice. Where the syntaxes differ the JS meaning is spelled out: \s is
// JS's whitespace class (RE2's has no NBSP, no \v, no Unicode spaces) and
// '.' stops at every JS line terminator. A user rule RE2 cannot run that
// JS can (a lookaround, a backreference) is not taken as literal text:
// redact reports it, and the frame's text is not stored rather than
// stored with what the rule was meant to hide.

import (
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// jsSpace is the members of JS's \s.
const jsSpace = `\t\n\x{0B}\f\r \x{A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}`

// jsRegexp rewrites a JS pattern's \s, \S and '.' (outside a class) for
// RE2 (a \S inside a class stays RE2's).
func jsRegexp(src string) string {
	var b strings.Builder
	inClass := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		switch {
		case c == '\\' && i+1 < len(src):
			n := src[i+1]
			i++
			switch {
			case n == 's' && inClass:
				b.WriteString(jsSpace)
			case n == 's':
				b.WriteString("[" + jsSpace + "]")
			case n == 'S' && !inClass:
				b.WriteString("[^" + jsSpace + "]")
			default:
				b.WriteByte('\\')
				b.WriteByte(n)
			}
		case c == '[' && !inClass:
			inClass = true
			b.WriteByte(c)
			// a ']' first in the class is a member in RE2 but closes an
			// empty class in JS; JS never has that form in these rules.
		case c == ']' && inClass:
			inClass = false
			b.WriteByte(c)
		case c == '.' && !inClass:
			b.WriteString(`[^\n\r\x{2028}\x{2029}]`)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

type piiPattern struct {
	kind     string
	re       *regexp.Regexp
	validate func(string) bool
}

var (
	piiOnce     sync.Once
	piiPatterns []piiPattern
)

func patterns() []piiPattern {
	piiOnce.Do(func() {
		p := func(kind, src string, v func(string) bool) piiPattern {
			return piiPattern{kind, regexp.MustCompile(jsRegexp(src)), v}
		}
		piiPatterns = []piiPattern{
			// [\s\S]*? : any character, lazily
			{"PRIVATE_KEY", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----(?s:.)*?-----END [A-Z ]*PRIVATE KEY-----`), nil},
			p("API_KEY", `sk-[A-Za-z0-9]{20,}`, nil),
			p("API_KEY", `ghp_[A-Za-z0-9]{20,}`, nil),
			p("API_KEY", `xoxb-[A-Za-z0-9-]+`, nil),
			p("API_KEY", `AIza[0-9A-Za-z_-]{35}`, nil),
			p("API_KEY", `AKIA[0-9A-Z]{16}`, nil),
			p("JWT", `eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`, nil),
			p("BEARER_TOKEN", `Bearer\s+[A-Za-z0-9._~+/=-]{20,}`, nil),
			p("CREDIT_CARD", `\b(?:\d[ -]*?){13,19}\b`, func(m string) bool {
				var d []byte
				for i := 0; i < len(m); i++ {
					if m[i] >= '0' && m[i] <= '9' {
						d = append(d, m[i])
					}
				}
				return len(d) >= 13 && len(d) <= 19 && luhn(d)
			}),
			p("SSN", `\b\d{3}-\d{2}-\d{4}\b`, nil),
		}
	})
	return piiPatterns
}

func luhn(d []byte) bool {
	sum := 0
	alt := false
	for i := len(d) - 1; i >= 0; i-- {
		n := int(d[i] - '0')
		if alt {
			n *= 2
			if n > 9 {
				n -= 9
			}
		}
		sum += n
		alt = !alt
	}
	return sum%10 == 0
}

// regexMeta is the class compileCustomRules escapes for a literal rule.
var regexMeta = lazyre.New(`[.*+?^${}()|[\]\\]`)

type cachedCustomRule struct {
	re *regexp.Regexp
	ok bool
}

const customRuleCacheMax = 256

var (
	customRuleMu    sync.RWMutex
	customRuleCache = make(map[string]cachedCustomRule)
)

// customRule compiles one user rule as compileCustomRules does: a valid
// regex (flags 'gu'), else the line as literal text. ok is false for a
// rule JS would run as a regex that RE2 cannot. Results are cached to avoid
// recompiling user rules on every OCR frame.
func customRule(rule string) (*regexp.Regexp, bool) {
	customRuleMu.RLock()
	if hit, found := customRuleCache[rule]; found {
		customRuleMu.RUnlock()
		return hit.re, hit.ok
	}
	customRuleMu.RUnlock()

	var entry cachedCustomRule
	if re, err := regexp.Compile(jsRegexp(rule)); err == nil {
		entry = cachedCustomRule{re: re, ok: true}
	} else if !jsRegexpValid(rule) {
		entry = cachedCustomRule{
			re: regexp.MustCompile(regexMeta.ReplaceAllStringFunc(rule, func(s string) string { return `\` + s })),
			ok: true,
		}
	}

	customRuleMu.Lock()
	if len(customRuleCache) >= customRuleCacheMax {
		clear(customRuleCache)
	}
	customRuleCache[rule] = entry
	customRuleMu.Unlock()
	return entry.re, entry.ok
}

// jsRegexpValid guesses whether JS accepts rule as a 'u' regex that RE2
// rejected: the JS-only constructs (lookarounds, backreferences, named
// groups in JS form). An unbalanced or otherwise broken pattern fails in
// both and is literal text.
func jsRegexpValid(rule string) bool {
	for _, k := range []string{"(?=", "(?!", "(?<=", "(?<!", `\k<`, `\1`, `\2`, `\3`, `\4`, `\5`, `\6`, `\7`, `\8`, `\9`} {
		if strings.Contains(rule, k) {
			return true
		}
	}
	return false
}

// redact is redactPII(text, {customRules}).redacted; ok is false when a
// rule cannot be applied (see the package comment).
func redact(text string, rules []string) (string, bool) {
	result := text
	type span struct{ start, end int }
	var spans []span
	for _, raw := range rules {
		rule := strings.TrimSpace(raw)
		if rule == "" {
			continue
		}
		re, ok := customRule(rule)
		if !ok {
			return "", false
		}
		for _, m := range re.FindAllStringIndex(result, -1) {
			if m[1] > m[0] {
				spans = append(spans, span{m[0], m[1]})
			}
		}
	}
	if len(spans) > 0 {
		sort.SliceStable(spans, func(i, j int) bool {
			if spans[i].start != spans[j].start {
				return spans[i].start < spans[j].start
			}
			return spans[i].end > spans[j].end
		})
		var b strings.Builder
		at := 0
		for _, s := range spans {
			if s.start < at {
				continue
			}
			b.WriteString(result[at:s.start])
			b.WriteString("[REDACTED:CUSTOM]")
			at = s.end
		}
		b.WriteString(result[at:])
		result = b.String()
	}
	for _, p := range patterns() {
		result = p.re.ReplaceAllStringFunc(result, func(m string) string {
			if p.validate != nil && !p.validate(m) {
				return m
			}
			return "[REDACTED:" + p.kind + "]"
		})
	}
	return result, true
}
