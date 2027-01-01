package herdrtranscript

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// JavaScript's `\s` (WhiteSpace and LineTerminator), for regexps that must
// match what V8's do. Go's `\s` is ASCII only.
const jsWS = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

// re compiles a JS regexp source after spelling `\s` and `\S` out.
func re(src string) *lazyre.Regexp {
	src = strings.ReplaceAll(src, `[^\s<]`, `[^`+jsWS+`<]`)
	src = strings.ReplaceAll(src, `\S`, `[^`+jsWS+`]`)
	src = strings.ReplaceAll(src, `[\s>]`, `[`+jsWS+`>]`)
	src = strings.ReplaceAll(src, `\s`, `[`+jsWS+`]`)
	return lazyre.New(src)
}

var (
	reANSI             = lazyre.New(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[()][0-9A-Za-z]|\x1b[=>78]`)
	reSystemReminder   = lazyre.New(`(?s)<system-reminder>.*?</system-reminder>`)
	reCodexMemCitation = lazyre.New(`(?s)<oai-mem-citation>.*?</oai-mem-citation>`)
	reCommandName      = lazyre.New(`(?s)<command-name>(.*?)</command-name>`)
	reCommandArgs      = lazyre.New(`(?s)<command-args>(.*?)</command-args>`)
	reCommandOut       = lazyre.New(`(?s)<local-command-(?:stdout|stderr)>(.*?)</local-command-(?:stdout|stderr)>`)
	reTaskSummary      = lazyre.New(`(?s)<task-notification>.*?<summary>(.*?)</summary>`)
	reAnyTag           = re(`^\s*<([a-z][a-z0-9-]*)>`)
	// pi's `/skill:<name> [args]`: the whole SKILL.md in front of what the user typed.
	rePiSkill       = lazyre.New(`^<skill name="([^"]+)" location="[^"]*">\r?\n(?s:.*?)\r?\n</skill>(?:\r?\n\r?\n((?s:.+)))?$`)
	reLeadingTag    = re(`^\s*<([a-z][a-z0-9_-]*)[\s>]`)
	reTeammateStart = re(`^(?:Another Claude session sent a message:\s*)?<teammate-message[\s>]`)
	reTeammate      = lazyre.New(`(?s)<teammate-message\b([^>]*)>(.*?)</teammate-message>`)
	reAttr          = lazyre.New(`([a-zA-Z_][\w-]*)="([^"]*)"`)
	reSetModel      = re("<local-command-stdout>(?:Set model to|Kept model as) (?:`([^`]+)`|([^\\s<]+))")
	reSetEffort     = lazyre.New("<local-command-stdout>(?:Set effort level to |Model reasoning effort set to `)([A-Za-z]+)")
	reTaskID        = re(`<task-id>\s*([A-Za-z0-9_-]{1,64})\s*</task-id>`)
	reOutputFile    = re(`<output-file>\s*([^<\n]+?)\s*</output-file>`)
	reInlineResult  = lazyre.New(`(?s)<result>(.*?)</result>`)
	reToolUseID     = re(`<tool-use-id>\s*([A-Za-z0-9_-]{1,128})\s*</tool-use-id>`)
	reDataURL       = lazyre.New(`(?s)^data:(image/[a-z+.-]+);base64,(.*)$`)
	reCodexContext  = re(`^\s*<([a-z][a-z0-9_]*)>`)
	reGuardianFence = re("(?s)^```(?:json)?\\s*\\n(.*?)\\n?```$")
	reShell         = lazyre.New(`(^|/)(ba|z)?sh$`)
)

func stripANSI(s string) string { return reANSI.ReplaceAllString(s, "") }

func stripReminders(s string) string { return reSystemReminder.ReplaceAllString(s, "") }

func stripCodexCitations(s string) string { return reCodexMemCitation.ReplaceAllString(s, "") }

// PlainMark is the invisible character herdr.PlainPrompt puts before a message
// that an agent would run as a shell command.
const PlainMark = '\u200b'

// stripPlainMark is a message without PlainMark: what the person typed.
func stripPlainMark(s string) string {
	t, ok := strings.CutPrefix(trimStart(s), string(PlainMark))
	if ok && (strings.HasPrefix(t, "!") || strings.HasPrefix(t, "$")) {
		return t
	}
	return s
}

func trim(s string) string { return jsonx.TrimJS(s) }

func trimStart(s string) string { return strings.TrimLeftFunc(s, jsonx.IsJSSpace) }

func trimEnd(s string) string { return strings.TrimRightFunc(s, jsonx.IsJSSpace) }

// truncate is the TS truncate: n UTF-16 units, never half a surrogate pair,
// then "\n…".
func truncate(s string, n int) string {
	units := 0
	for i, r := range s {
		w := 1
		if r > 0xFFFF {
			w = 2
		}
		if units+w > n {
			return s[:i] + "\n…"
		}
		units += w
	}
	return s
}

// truncateResult is the TS truncateResult: truncate for what a call
// answered, keeping the lines `alma send` printed past the cut (bin/alma's
// "✅ Sent <path> to the user: …" and the caption's under it). The chats show
// a sent file from its line, and one sent at the end of a long build log was
// never shown.
func truncateResult(s string, n int) string {
	out := truncate(s, n)
	if out == s {
		return s
	}
	from := len(out) - len("\n…")
	if s[from] == '\n' {
		from++
	} else { // half a line says nothing: from its start
		from = strings.LastIndexByte(s[:from], '\n') + 1
	}
	// A caption cut away from the line of its file: both again, past the cut.
	if from > 0 && CaptionLine(s[from:]) != "" {
		prev := strings.LastIndexByte(s[:from-1], '\n') + 1
		if SentLine(s[prev:from-1]) != "" {
			from = prev
			out = strings.TrimSuffix(s[:prev], "\n") + "\n…"
		}
	}
	rest := s[from:]
	if !strings.Contains(rest, sentMark) {
		return out
	}
	lines := strings.Split(rest, "\n")
	for i, line := range lines {
		if SentLine(line) == "" {
			continue
		}
		out += "\n" + strings.TrimRight(line, " \t\r")
		if i+1 < len(lines) && CaptionLine(lines[i+1]) != "" {
			out += "\n" + strings.TrimRight(lines[i+1], " \t\r")
		}
	}
	return out
}

const (
	sentMark   = "✅ Sent "
	sentFile   = " to the user: it shows in their Alma chat as a file they can open."
	sentWidget = " to the user: their Alma chat draws it as a live widget."
	// captionMark starts the line right after a SentLine that says what the
	// file is (a widget's title).
	captionMark = "Caption: "
)

// CaptionLine is the caption in the first line of s, "" when that line has
// none. It counts only right after a SentLine.
func CaptionLine(s string) string {
	c, ok := strings.CutPrefix(s, captionMark)
	if !ok {
		return ""
	}
	c, _, _ = strings.Cut(c, "\n")
	return strings.Trim(c, " \t\r")
}

// SentLine is the path in a line `alma send file|photo|widget …` prints in a
// herdr pane once the file is sent, "" for any other line.
func SentLine(line string) string {
	p, ok := strings.CutPrefix(strings.TrimRight(line, " \t\r"), sentMark)
	if !ok {
		return ""
	}
	if f, ok := strings.CutSuffix(p, sentFile); ok {
		return f
	}
	if f, ok := strings.CutSuffix(p, sentWidget); ok {
		return f
	}
	return ""
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// collapse is s.split(/\s+/).filter(Boolean).join(' ').
func collapse(s string) string { return strings.Join(strings.FieldsFunc(s, jsonx.IsJSSpace), " ") }

// unescapeXml replaces in the TS order: &lt; &gt; &quot; &apos; then &amp;.
func unescapeXML(s string) string {
	s = strings.ReplaceAll(s, "&lt;", "<")
	s = strings.ReplaceAll(s, "&gt;", ">")
	s = strings.ReplaceAll(s, "&quot;", `"`)
	s = strings.ReplaceAll(s, "&apos;", "'")
	return strings.ReplaceAll(s, "&amp;", "&")
}

// lineTerminator reports whether r ends a line for a JS multiline regexp.
func lineTerminator(r rune) bool { return r == '\n' || r == '\r' || r == 0x2028 || r == 0x2029 }

// trimLineEnds is .replace(/[ \t]+$/gm, ”): the spaces and tabs before
// every line terminator and at the end.
func trimLineEnds(s string) string {
	var b strings.Builder
	run := -1 // start of the pending [ \t] run
	for i, r := range s {
		if r == ' ' || r == '\t' {
			if run < 0 {
				run = i
			}
			continue
		}
		if run >= 0 {
			if !lineTerminator(r) {
				b.WriteString(s[run:i])
			}
			run = -1
		}
		b.WriteRune(r)
	}
	return b.String()
}

// exitCodeFailed is /^Exit code: (\d+)/m.exec(raw) with exit[1] !== '0'.
func exitCodeFailed(raw string) bool {
	at := 0
	for {
		rest := raw[at:]
		if strings.HasPrefix(rest, "Exit code: ") {
			d := rest[len("Exit code: "):]
			n := 0
			for n < len(d) && d[n] >= '0' && d[n] <= '9' {
				n++
			}
			if n > 0 {
				return d[:n] != "0"
			}
		}
		// The next line start.
		next := -1
		for i, r := range rest {
			if lineTerminator(r) {
				next = at + i + utf8.RuneLen(r)
				break
			}
		}
		if next < 0 {
			return false
		}
		at = next
	}
}

// jsLower is String.prototype.toLowerCase. Go's ToLower maps each rune on
// its own; JS's differs only where SpecialCasing says (a dotted capital I
// becomes two code points, a capital sigma depends on its neighbours), so a
// string with either is unsure.
func jsLower(s string) string {
	if strings.ContainsAny(s, "İΣ") {
		unsure()
	}
	return strings.ToLower(s)
}

// parseInt is Number.parseInt(String(raw), 10) for a query string: NaN is
// ok=false.
func parseInt(raw string) (float64, bool) {
	s := trimStart(raw)
	neg := false
	if s != "" && (s[0] == '-' || s[0] == '+') {
		neg = s[0] == '-'
		s = s[1:]
	}
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	if n == 0 {
		return 0, false
	}
	f, _ := strconv.ParseFloat(s[:n], 64) // ±Inf past the range, as V8
	if neg {
		f = -f
	}
	return f, true
}

// ParseInt is parseInt for the herdr routes' query values.
func ParseInt(raw string) (float64, bool) { return parseInt(raw) }
