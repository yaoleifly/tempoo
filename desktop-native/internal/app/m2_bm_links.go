package app

import (
	"regexp"
	"strings"
)

// beautiful-mermaid reads a node's name as [\w-]+, so in "A-->B", as most
// models write it, the name is "A--" and the link is lost; "A --> |yes| B"
// and "A--yes-->B" lose theirs too. m2BmLinks writes the links of a
// flowchart the one way it reads: apart from the nodes, the label right
// after the arrow, one statement a line.

var (
	m2BmFlowHead = regexp.MustCompile(`^\s*(?:graph|flowchart)(?:-elk)?\b`)
	// Lines that hold no links.
	m2BmPlain = regexp.MustCompile(`^\s*(?:%%|subgraph\b|end\s*;?\s*$|direction\s|classDef\s|class\s|style\s|linkStyle\s|click\s|accTitle|accDescr)`)
	// Mermaid's own lexer (flow.jison): a whole link, and the start and
	// ends of one with its text inside.
	m2BmLink    = regexp.MustCompile(`^<?(?:-{2,}[->xo]|={2,}[=>xo]|-\.+-[>xo]?)`)
	m2BmLinkIn  = regexp.MustCompile(`^<?(?:--|==|-\.)`)
	m2BmLinkEnd = map[byte]*regexp.Regexp{
		'-': regexp.MustCompile(`-{2,}[->xo]`),
		'=': regexp.MustCompile(`={2,}[=>xo]`),
		'.': regexp.MustCompile(`\.+-[>xo]?`),
	}
	m2BmLabel = regexp.MustCompile(`^\s*\|[^|]*\|`)
	// A cross or a circle at both ends: A x--x B.
	m2BmLinkBoth = regexp.MustCompile(`^[xo](?:-{2,}|={2,}|-\.+-)[xo]`)
	m2BmNodeEnd  = regexp.MustCompile(`[\w\])}]\s+$`)
)

func m2BmLinks(code string) string {
	lines := strings.Split(code, "\n")
	head := -1
	front := false
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if t == "---" && (front || strings.TrimSpace(strings.Join(lines[:i], "")) == "") {
			front = !front
			continue
		}
		if front || t == "" || strings.HasPrefix(t, "%%") {
			continue
		}
		if !m2BmFlowHead.MatchString(l) {
			return code
		}
		head = i
		break
	}
	if head < 0 {
		return code
	}
	if a, b, ok := strings.Cut(lines[head], ";"); ok { // graph TD; A-->B
		lines[head] = a + "\n" + m2BmLinkLine(b)
	}
	for i := head + 1; i < len(lines); i++ {
		if !m2BmPlain.MatchString(lines[i]) {
			lines[i] = m2BmLinkLine(lines[i])
		}
	}
	return strings.Join(lines, "\n")
}

func m2BmLinkLine(l string) string {
	if !strings.Contains(l, "--") && !strings.Contains(l, "==") && !strings.Contains(l, "-.") {
		return l
	}
	var b strings.Builder
	for i := 0; i < len(l); {
		rest := l[i:]
		if m := m2BmLink.FindString(rest); m != "" {
			b.WriteString(" " + m2BmLinkAs(m))
			i += len(m)
			if t := m2BmLabel.FindString(l[i:]); t != "" {
				b.WriteString(strings.TrimSpace(t))
				i += len(t)
			}
			b.WriteByte(' ')
			continue
		}
		if m := m2BmLinkBoth.FindString(rest); m != "" && m2BmNodeEnd.MatchString(l[:i]) {
			l = l[:i] + "<" + l[i+1:]
			continue
		}
		if m := m2BmLinkIn.FindString(rest); m != "" {
			after := rest[len(m):]
			if at := m2BmLinkEnd[m[len(m)-1]].FindStringIndex(after); at != nil && strings.TrimSpace(after[:at[0]]) != "" {
				text, end := strings.TrimSpace(after[:at[0]]), after[at[0]:at[1]]
				if end[0] == '.' {
					end = "-" + end
				}
				end = m2BmLinkAs(end)
				if end == "-.->" {
					end = ".->"
				}
				b.WriteString(" " + m + " " + text + " " + end + " ")
				i += len(m) + at[1]
				continue
			}
			// Still being written.
			b.WriteString(" " + rest)
			break
		}
		n := 1
		switch c := l[i]; {
		case c == ';':
			b.WriteByte('\n')
			i++
			continue
		case c == '[' || c == '(' || c == '{':
			n = m2BmBracket(rest)
		case c == '>' && i > 0 && m2BmWord(l[i-1]): // A>text]
			if e := strings.IndexByte(rest, ']'); e > 0 {
				n = e + 1
			}
		}
		b.WriteString(rest[:n])
		i += n
	}
	return b.String()
}

// m2BmLinkAs is link in the few forms the renderer knows: any length, and
// a cross or a circle at its end, as a plain arrow.
func m2BmLinkAs(link string) string {
	s := ""
	if link[0] == '<' {
		s, link = "<", link[1:]
	}
	arrow := strings.IndexByte(">xo", link[len(link)-1]) >= 0
	switch {
	case link[0] == '=' && arrow:
		return s + "==>"
	case link[0] == '=':
		return s + "==="
	case link[1] == '.' && arrow:
		return s + "-.->"
	case link[1] == '.':
		return s + "-.-"
	case arrow:
		return s + "-->"
	}
	return s + "---"
}

func m2BmWord(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// m2BmBracket is the length of the label s starts with, to its closing
// bracket; one still being written goes to the end.
func m2BmBracket(s string) int {
	open := s[0]
	end := map[byte]byte{'[': ']', '(': ')', '{': '}'}[open]
	i := 0
	for i < len(s) && strings.IndexByte("[({/\\", s[i]) >= 0 {
		i++
	}
	heads := i
	if i < len(s) && s[i] == '"' {
		if q := strings.IndexByte(s[i+1:], '"'); q >= 0 {
			i += q + 2
		}
	} else {
		i, heads = 1, 1
	}
	depth := strings.Count(s[:heads], s[:1])
	for ; i < len(s); i++ {
		switch s[i] {
		case open:
			depth++
		case end:
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return len(s)
}
