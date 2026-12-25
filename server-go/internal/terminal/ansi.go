package terminal

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The four passes of stripTerminalAnsi (electron/terminalManager.ts). The
// patterns are ASCII-only and RE2's leftmost-first matching picks what V8's
// backtracking picks for them.
var (
	oscRe     = lazyre.New(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	csiRe     = lazyre.New(`[\x1b\x{9b}][\[\]()#;?]*(?:[0-9]{1,4}(?:;[0-9]{0,4})*)?[0-9A-PR-TZcf-ntqry=><~]`)
	keypadRe  = lazyre.New(`\x1b[=>]`)
	controlRe = lazyre.New(`[\x00-\x08\x0b\x0c\x0e-\x1f]`)
	crlfRe    = lazyre.New(`\r\n?`)
	blanksRe  = lazyre.New(`\n{3,}`)
	printfRe  = lazyre.New(`printf '%s(?::%s)?\\n'`)
	// JS `\s` spelled out (RE2's \s is ASCII only).
	promptNoiseRe = lazyre.New(`^[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}%\x{2500}-\x{257f}\x{2800}-\x{28ff}\x{e0a0}-\x{e0d7}\x{f000}-\x{f2ff}]*$`)
)

// StripANSI is stripTerminalAnsi: OSC, CSI, keypad-mode switches and stray
// control bytes go; tab, newline and carriage return stay.
func StripANSI(s string) string {
	s = oscRe.ReplaceAllLiteralString(s, "")
	s = csiRe.ReplaceAllLiteralString(s, "")
	s = keypadRe.ReplaceAllLiteralString(s, "")
	return controlRe.ReplaceAllLiteralString(s, "")
}

// normalizeNewlines is .replace(/\r\n?/g, '\n').
func normalizeNewlines(s string) string { return crlfRe.ReplaceAllLiteralString(s, "\n") }

// readableOutput is GET /api/terminal/:id/output without ?raw=1: stripped,
// with the lines exec injects dropped.
func readableOutput(raw string) string {
	lines := strings.Split(normalizeNewlines(StripANSI(raw)), "\n")
	out := lines[:0]
	for _, l := range lines {
		if strings.Contains(l, "__ALMA_S_") || strings.Contains(l, "__ALMA_E_") || printfRe.MatchString(l) {
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// execParse is execAndWait's per-chunk check of everything captured so
// far: ok once the end marker with its exit status has arrived.
func execParse(buf, startMarker, endMarker string, endRe *regexp.Regexp) (output string, exitCode float64, ok bool) {
	clean := normalizeNewlines(StripANSI(buf))
	m := endRe.FindStringSubmatch(clean)
	if m == nil {
		return "", 0, false
	}
	lines := strings.Split(clean, "\n")
	startIdx := -1
	for i, l := range lines {
		if jsonx.TrimJS(l) == startMarker {
			startIdx = i
			break
		}
	}
	if startIdx == -1 {
		for i, l := range lines {
			if strings.Contains(l, startMarker) {
				startIdx = i
				break
			}
		}
	}
	endIdx := -1
	for i, l := range lines {
		if strings.Contains(l, endMarker+":") {
			endIdx = i
			break
		}
	}
	from, to := 0, len(lines)
	if startIdx >= 0 {
		from = startIdx + 1
	}
	if endIdx >= 0 {
		to = endIdx
	}
	var kept []string
	if from < to { // Array.prototype.slice: empty when from >= to
		for _, l := range lines[from:to] {
			if strings.Contains(l, "__ALMA_") || strings.Contains(l, "printf '%s") || promptNoiseRe.MatchString(l) {
				continue
			}
			kept = append(kept, l)
		}
	}
	output = jsonx.TrimJS(blanksRe.ReplaceAllLiteralString(strings.Join(kept, "\n"), "\n\n"))
	code, _ := strconv.ParseFloat(m[1], 64) // Number("-?\d+"); overflow is ±Inf, as in JS
	return output, code, true
}
