package herdrtranscript

import (
	"strings"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Codex's code mode (0.172+): the model runs its tools from a JavaScript
// cell, a `custom_tool_call` named `exec`, and each command it starts comes
// back later as an `item_completed` CommandExecution event. This is
// codex-cell.ts: the cell read for the commands it asks for. It works on
// UTF-16 code units, as the TypeScript does, so indexes and escapes come
// out the same.

type codexCellCommand struct {
	command       string
	justification string
	asks          bool // it asks to run outside the sandbox (justification is set)
}

type codexCell struct {
	commands []codexCellCommand
	tools    []string
	polls    bool
}

// cellVal is a value read from the cell; ok=false is null (not known).
type cellVal struct {
	v  []uint16
	ok bool
}

type cellRead struct {
	cellVal
	end int
}

func isCellSpace(c uint16) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f'
}

func isIdentStart(c uint16) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '_' || c == '$'
}

// isWordUnit is a JavaScript regexp `\w`.
func isWordUnit(c uint16) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_'
}

func isIdentPart(c uint16) bool { return isWordUnit(c) || c == '$' }

func isHexUnit(c uint16) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func hexValue(s []uint16) int {
	n := 0
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9':
			n = n*16 + int(c-'0')
		case c >= 'a' && c <= 'f':
			n = n*16 + int(c-'a') + 10
		default:
			n = n*16 + int(c-'A') + 10
		}
	}
	return n
}

// identLen is the length of the identifier at i (IDENT), 0 when none.
func identLen(s []uint16, i int) int {
	if i >= len(s) || !isIdentStart(s[i]) {
		return 0
	}
	j := i + 1
	for j < len(s) && isIdentPart(s[j]) {
		j++
	}
	return j - i
}

func hasUnits(s []uint16, i int, lit string) bool {
	if i < 0 || i+len(lit) > len(s) {
		return false
	}
	for k := 0; k < len(lit); k++ {
		if s[i+k] != uint16(lit[k]) {
			return false
		}
	}
	return true
}

func unitsEq(v cellVal, lit string) bool {
	return v.ok && len(v.v) == len(lit) && hasUnits(v.v, 0, lit)
}

// unitsString is the value as a Go string; a lone surrogate (which V8
// keeps and Go can't) is unsure.
func unitsString(v []uint16) string {
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c >= 0xd800 && c <= 0xdbff && i+1 < len(v) && v[i+1] >= 0xdc00 && v[i+1] <= 0xdfff {
			i++
			continue
		}
		if c >= 0xd800 && c <= 0xdfff {
			unsure()
		}
	}
	return string(utf16.Decode(v))
}

func cellDecodeEscape(s []uint16, i int) ([]uint16, int) {
	if i >= len(s) {
		return nil, i + 1
	}
	c := s[i]
	switch c {
	case 'n':
		return []uint16{'\n'}, i + 1
	case 't':
		return []uint16{'\t'}, i + 1
	case 'r':
		return []uint16{'\r'}, i + 1
	case 'b':
		return []uint16{'\b'}, i + 1
	case 'f':
		return []uint16{'\f'}, i + 1
	case 'v':
		return []uint16{'\v'}, i + 1
	case '0':
		return []uint16{0}, i + 1
	case '\n':
		return nil, i + 1
	case 'x':
		if i+3 <= len(s) && isHexUnit(s[i+1]) && isHexUnit(s[i+2]) {
			return []uint16{uint16(hexValue(s[i+1 : i+3]))}, i + 3
		}
		return []uint16{'x'}, i + 1
	case 'u':
		if i+1 < len(s) && s[i+1] == '{' {
			close := -1
			for k := i + 2; k < len(s); k++ {
				if s[k] == '}' {
					close = k
					break
				}
			}
			var h []uint16
			if close > 0 {
				h = s[i+2 : close]
			}
			ok := len(h) >= 1 && len(h) <= 6
			for _, d := range h {
				ok = ok && isHexUnit(d)
			}
			if ok && hexValue(h) <= 0x10ffff {
				cp := hexValue(h)
				if cp > 0xffff {
					r1, r2 := utf16.EncodeRune(rune(cp))
					return []uint16{uint16(r1), uint16(r2)}, close + 1
				}
				return []uint16{uint16(cp)}, close + 1
			}
			return []uint16{'u'}, i + 1
		}
		if i+5 <= len(s) && isHexUnit(s[i+1]) && isHexUnit(s[i+2]) && isHexUnit(s[i+3]) && isHexUnit(s[i+4]) {
			return []uint16{uint16(hexValue(s[i+1 : i+5]))}, i + 5
		}
		return []uint16{'u'}, i + 1
	}
	return []uint16{c}, i + 1
}

// cellReadQuoted is the quoted string starting at i (`"…"` or `'…'`).
func cellReadQuoted(s []uint16, i int) cellRead {
	q := s[i]
	out := []uint16{}
	j := i + 1
	for j < len(s) {
		c := s[j]
		if c == q {
			return cellRead{cellVal{out, true}, j + 1}
		}
		if c == '\\' {
			text, end := cellDecodeEscape(s, j+1)
			out = append(out, text...)
			j = end
			continue
		}
		out = append(out, c)
		j++
	}
	return cellRead{cellVal{}, len(s)}
}

// cellExprEnd is where the `${…}` expression starting at i ends: its `}`.
func cellExprEnd(s []uint16, i int) int {
	depth := 0
	j := i
	for j < len(s) {
		c := s[j]
		if c == '"' || c == '\'' {
			j = cellReadQuoted(s, j).end
			continue
		}
		if c == '`' {
			j = cellReadTemplate(s, j, false, map[string]cellVal{}).end
			continue
		}
		if c == '{' {
			depth++
		} else if c == '}' {
			if depth == 0 {
				return j
			}
			depth--
		}
		j++
	}
	return len(s)
}

func trimCellSpace(s []uint16) []uint16 {
	for len(s) > 0 && isCellSpace(s[0]) {
		s = s[1:]
	}
	for len(s) > 0 && isCellSpace(s[len(s)-1]) {
		s = s[:len(s)-1]
	}
	return s
}

// cellReadTemplate is the template at i (its backtick); `${name}` takes a
// known constant's value.
func cellReadTemplate(s []uint16, i int, raw bool, consts map[string]cellVal) cellRead {
	out := cellVal{[]uint16{}, true}
	j := i + 1
	for j < len(s) {
		c := s[j]
		if c == '`' {
			return cellRead{out, j + 1}
		}
		if c == '\\' {
			if raw {
				if out.ok {
					out.v = append(out.v, s[j:min(j+2, len(s))]...)
				}
				j += 2
				continue
			}
			text, end := cellDecodeEscape(s, j+1)
			if out.ok {
				out.v = append(out.v, text...)
			}
			j = end
			continue
		}
		if c == '$' && j+1 < len(s) && s[j+1] == '{' {
			end := cellExprEnd(s, j+2)
			name := trimCellSpace(s[j+2 : end])
			v, known := cellVal{}, false
			if n := identLen(name, 0); n > 0 && n == len(name) {
				v, known = consts[string(utf16.Decode(name))]
			}
			if out.ok && known && v.ok {
				out.v = append(out.v, v.v...)
			} else {
				out = cellVal{}
			}
			j = end + 1
			continue
		}
		if out.ok {
			out.v = append(out.v, c)
		}
		j++
	}
	return cellRead{cellVal{}, len(s)}
}

func cellSkipSpace(s []uint16, i int) int {
	for i < len(s) && isCellSpace(s[i]) {
		i++
	}
	return i
}

// cellReadValue is a value at i: a string literal, a template (String.raw
// too), or a constant by name; nil when none is there.
func cellReadValue(s []uint16, i int, consts map[string]cellVal) *cellRead {
	i = cellSkipSpace(s, i)
	if i < len(s) {
		switch s[i] {
		case '"', '\'':
			r := cellReadQuoted(s, i)
			return &r
		case '`':
			r := cellReadTemplate(s, i, false, consts)
			return &r
		}
	}
	if hasUnits(s, i, "String.raw`") {
		r := cellReadTemplate(s, i+10, true, consts)
		return &r
	}
	n := identLen(s, i)
	if n == 0 {
		return nil
	}
	v := consts[string(utf16.Decode(s[i:i+n]))]
	return &cellRead{v, i + n}
}

// cellReadObject is the properties of the object literal whose `{` is at i.
func cellReadObject(s []uint16, i int, consts map[string]cellVal) map[string]cellVal {
	props := map[string]cellVal{}
	depth := 0
	j := i
	expectKey := false
	for j < len(s) {
		c := s[j]
		if c == '"' || c == '\'' {
			j = cellReadQuoted(s, j).end
			continue
		}
		if c == '`' {
			j = cellReadTemplate(s, j, false, consts).end
			continue
		}
		if c == '{' || c == '(' || c == '[' {
			depth++
			if depth == 1 {
				expectKey = true
			}
			j++
			continue
		}
		if c == '}' || c == ')' || c == ']' {
			depth--
			j++
			if depth == 0 {
				return props
			}
			continue
		}
		if depth == 1 && c == ',' {
			expectKey = true
			j++
			continue
		}
		if depth == 1 && expectKey && isIdentStart(c) {
			n := identLen(s, j)
			name := string(utf16.Decode(s[j : j+n]))
			after := cellSkipSpace(s, j+n)
			expectKey = false
			if after < len(s) && s[after] == ':' {
				if v := cellReadValue(s, after+1, consts); v != nil {
					props[name] = v.cellVal
					j = v.end
				} else {
					props[name] = cellVal{}
					j = after + 1
				}
				continue
			}
			if after < len(s) && (s[after] == ',' || s[after] == '}') {
				props[name] = consts[name]
			}
			j = after
			continue
		}
		if !isCellSpace(c) {
			expectKey = false
		}
		j++
	}
	return props
}

// cellDecl finds the next `const|let|var name =` from i: where its value
// starts and the name, or -1.
func cellDecl(s []uint16, from int) (int, string) {
	for at := from; at < len(s); at++ {
		if at > 0 && isWordUnit(s[at-1]) {
			continue
		}
		for _, kw := range []string{"const", "let", "var"} {
			if !hasUnits(s, at, kw) {
				continue
			}
			q := at + len(kw)
			if q >= len(s) || !isCellSpace(s[q]) {
				continue
			}
			q = cellSkipSpace(s, q)
			n := identLen(s, q)
			if n == 0 {
				continue
			}
			name := string(utf16.Decode(s[q : q+n]))
			q = cellSkipSpace(s, q+n)
			if q < len(s) && s[q] == '=' {
				return q + 1, name
			}
		}
	}
	return -1, ""
}

// cellCall finds the next `tools.name(` from i: the index after its `(`
// and the name, or -1.
func cellCall(s []uint16, from int) (int, string) {
	for at := from; at < len(s); at++ {
		if at > 0 && isWordUnit(s[at-1]) {
			continue
		}
		if !hasUnits(s, at, "tools.") {
			continue
		}
		q := at + len("tools.")
		k := q
		for k < len(s) && isWordUnit(s[k]) {
			k++
		}
		if k == q {
			continue
		}
		name := string(utf16.Decode(s[q:k]))
		k = cellSkipSpace(s, k)
		if k < len(s) && s[k] == '(' {
			return k + 1, name
		}
	}
	return -1, ""
}

// parseCodexCell is parseCodexCell: the commands a cell asks for, the
// tools it calls, and whether it only polls running commands.
func parseCodexCell(js string) codexCell {
	s := utf16.Encode([]rune(js))
	consts := map[string]cellVal{}
	for last := 0; ; {
		at, name := cellDecl(s, last)
		if at < 0 {
			break
		}
		last = at
		// `const base = "…", wt = "…";` declares several names in one
		// statement: after a declarator ends at a `,` the next one starts
		// there, with no keyword of its own.
		from := at
		for name != "" {
			v := cellReadValue(s, from, consts)
			if v == nil {
				consts[name] = cellVal{}
				break
			}
			// Only a whole literal counts: `const a = "x" + y` is not "x".
			k := cellSkipSpace(s, v.end)
			whole := k >= len(s) || s[k] == ';' || s[k] == '\n' || s[k] == ','
			if whole {
				consts[name] = v.cellVal
			} else {
				consts[name] = cellVal{}
			}
			last = v.end
			if k >= len(s) || s[k] != ',' {
				break
			}
			q := cellSkipSpace(s, k+1)
			n := identLen(s, q)
			if n == 0 {
				break
			}
			name = string(utf16.Decode(s[q : q+n]))
			eq := cellSkipSpace(s, q+n)
			if eq >= len(s) || s[eq] != '=' || (eq+1 < len(s) && s[eq+1] == '=') {
				break
			}
			from = eq + 1
		}
	}

	var cell codexCell
	polls := true
	for last := 0; ; {
		at, name := cellCall(s, last)
		if at < 0 {
			break
		}
		last = at
		cell.tools = append(cell.tools, name)
		open := cellSkipSpace(s, at)
		props := map[string]cellVal{}
		if open < len(s) && s[open] == '{' {
			props = cellReadObject(s, open, consts)
		}
		if name == "exec_command" {
			c := codexCellCommand{}
			if cmd := props["cmd"]; cmd.ok {
				c.command = unitsString(cmd.v)
			}
			if unitsEq(props["sandbox_permissions"], "require_escalated") {
				c.asks = true
				if j := props["justification"]; j.ok {
					c.justification = unitsString(j.v)
				}
			}
			cell.commands = append(cell.commands, c)
		}
		if name != "write_stdin" || !unitsEq(props["chars"], "") {
			polls = false
		}
	}
	cell.polls = polls && len(cell.tools) > 0
	return cell
}

var reCodexCellHeader = lazyre.New(`^Script (completed|failed|running with cell ID ([^ \t\n\r\v\f]+))\r?\n(?:Wall time [^\n]*\n)?(?:Output:\r?\n)?`)

// codexCellResult: one command of a cell, as the cell's own output reports
// it: `{"chunk_id":"…","exit_code":0,"output":"…"}` once it finished, or
// `{"chunk_id":"…","session_id":25916}` while it still runs.
type codexCellResult struct {
	index     int
	output    string
	hasOutput bool
	exit      float64
	hasExit   bool
	running   bool
	reason    string
}

// codexCellResults: the commands a completed cell reports, one
// `[index,{…}]` line each.
func codexCellResults(text string) []codexCellResult {
	var out []codexCellResult
	for _, line := range strings.Split(text, "\n") {
		t := trim(line)
		if len(t) < 3 || t[0] != '[' || t[1] < '0' || t[1] > '9' {
			continue
		}
		v, err := jsonx.Parse([]byte(t))
		if err != nil {
			continue
		}
		arr, ok := v.([]any)
		if !ok || len(arr) < 2 {
			continue
		}
		idx, ok := arr[0].(float64)
		if !ok {
			continue
		}
		r := codexCellResult{index: int(idx)}
		switch val := arr[1].(type) {
		case string:
			if val != "" {
				r.reason = val
				out = append(out, r)
			}
			continue
		case *jsonx.Object:
			if s, has := val.Get("output"); has {
				if str, isStr := s.(string); isStr {
					r.output, r.hasOutput = str, true
				}
			}
			if e, has := val.Get("exit_code"); has {
				if f, isNum := e.(float64); isNum {
					r.exit, r.hasExit = f, true
				}
			} else if s, has := val.Get("session_id"); has {
				if _, isNum := s.(float64); isNum {
					r.running = true
				}
			}
			if reason, has := val.Get("reason"); has {
				if str, isStr := reason.(string); isStr {
					r.reason = str
				}
			}
		default:
			continue
		}
		out = append(out, r)
	}
	return out
}

// codexCellOutput is codexCellOutput: how a cell ended ("completed",
// "failed", "running" or "" when the text has no cell header) and what it
// printed, the header cut.
func codexCellOutput(text string) (state, rest string, results []codexCellResult) {
	m := reCodexCellHeader.FindStringSubmatchIndex(text)
	if m == nil {
		return "", text, nil
	}
	switch text[m[2]:m[3]] {
	case "completed":
		state = "completed"
	case "failed":
		state = "failed"
	default:
		state = "running"
	}
	rest = text[m[1]:]
	return state, rest, codexCellResults(rest)
}

var reCodexDeclined = lazyre.New(`\b(rejected|declined|denied) by (the )?user\b|\buser (rejected|declined|denied)\b`)

// codexCellDeclined is the TypeScript's case-insensitive test, which folds
// ASCII letters only.
func codexCellDeclined(text string) bool {
	return reCodexDeclined.MatchString(strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, text))
}
