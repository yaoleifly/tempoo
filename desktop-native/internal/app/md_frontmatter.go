package app

import (
	"strings"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// A Markdown file's YAML front matter (a SKILL.md's name and description)
// is the file's metadata, not prose: fed to the parser raw, its opening
// --- draws a rule and its closing --- turns the lines above into a setext
// heading. The preview shows it as GitHub does instead: a table of its
// keys over their values, or, when it holds more than plain `key: value`
// lines (lists, block scalars, nesting), a yaml code block.

// mdFrontmatterKey is a plain top-level `key: value` line.
var mdFrontmatterKey = lazyre.New(`^([A-Za-z0-9_][A-Za-z0-9_.-]*)[ \t]*:(?:[ \t]+(.*))?$`)

// mdSplitFrontmatter splits src's leading front matter from the rest: the
// lines between a first line of --- and the next line of --- (or ...).
// ok is false when src does not start with front matter.
func mdSplitFrontmatter(src string) (fm, rest string, ok bool) {
	s := strings.TrimPrefix(src, "\uFEFF")
	if !strings.HasPrefix(s, "---") {
		return "", src, false
	}
	nl := strings.IndexByte(s, '\n')
	if nl < 0 || strings.TrimRight(s[:nl], " \t\r") != "---" {
		return "", src, false
	}
	body := s[nl+1:]
	for i := 0; i <= len(body); {
		end := strings.IndexByte(body[i:], '\n')
		line, next := body[i:], len(body)+1
		if end >= 0 {
			line, next = body[i:i+end], i+end+1
		}
		if t := strings.TrimRight(line, " \t\r"); t == "---" || t == "..." {
			if next > len(body) {
				next = len(body)
			}
			return body[:i], body[next:], true
		}
		i = next
	}
	return "", src, false
}

// mdFrontmatterMarkdown is src with its front matter, if any, as Markdown
// the preview draws cleanly (see above); src without any comes back as is.
func mdFrontmatterMarkdown(src string) string {
	fm, rest, ok := mdSplitFrontmatter(src)
	if !ok {
		return src
	}
	fm = strings.ReplaceAll(fm, "\r\n", "\n")
	if !mdLooksLikeYaml(fm) {
		return src // a thematic break opening the document, not metadata
	}
	var keys, vals []string
	table := true
	for _, line := range strings.Split(strings.TrimRight(fm, "\n"), "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m := mdFrontmatterKey.FindStringSubmatch(strings.TrimRight(line, " \t"))
		if m == nil || m[2] == "" || strings.ContainsAny(m[2][:1], "|>&*!") {
			table = false
			break
		}
		keys = append(keys, mdTableCell(m[1]))
		vals = append(vals, mdTableCell(mdYamlScalar(m[2])))
	}
	var b strings.Builder
	switch {
	case table && len(keys) == 0:
		// Empty front matter: nothing to show.
	case table:
		b.WriteString("| " + strings.Join(keys, " | ") + " |\n|")
		b.WriteString(strings.Repeat(" --- |", len(keys)))
		b.WriteString("\n| " + strings.Join(vals, " | ") + " |\n\n")
	default:
		fence := "```"
		for strings.Contains(fm, fence) {
			fence += "`"
		}
		b.WriteString(fence + "yaml\n" + strings.TrimRight(fm, "\n") + "\n" + fence + "\n\n")
	}
	b.WriteString(strings.TrimLeft(rest, "\r\n"))
	return b.String()
}

// mdLooksLikeYaml reports whether front matter's first statement is a
// mapping key, as SKILL.md's, Jekyll's and Hugo's are (or it is empty).
func mdLooksLikeYaml(fm string) bool {
	for _, line := range strings.Split(fm, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		return mdFrontmatterKeyStart.MatchString(t)
	}
	return true
}

var mdFrontmatterKeyStart = lazyre.New(`^["']?[A-Za-z0-9_][A-Za-z0-9_. -]*["']?[ \t]*:([ \t]|$)`)

// mdYamlScalar is a plain scalar's text: a quoted one unquoted, a trailing
// comment dropped.
func mdYamlScalar(v string) string {
	v = strings.TrimSpace(v)
	if n := len(v); n >= 2 && (v[0] == '"' && v[n-1] == '"') {
		return strings.NewReplacer(`\"`, `"`, `\\`, `\`, `\n`, " ").Replace(v[1 : n-1])
	}
	if n := len(v); n >= 2 && v[0] == '\'' && v[n-1] == '\'' {
		return strings.ReplaceAll(v[1:n-1], "''", "'")
	}
	if i := strings.Index(v, " #"); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	return v
}

// mdTableCell is text as a table cell shows it literally: its Markdown
// punctuation (and the cell's own |) escaped.
func mdTableCell(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune("\\`*_{}[]<>()#+-.!|~$&", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// mdSource is the open file's Markdown as the preview parses it: its front
// matter drawn as a table (or yaml block), converted once per content.
func (st *artFilesState) mdSource() string {
	src := st.view.content.Content
	if !strings.HasPrefix(strings.TrimPrefix(src, "\uFEFF"), "---") {
		return src
	}
	if src != st.fmSrc {
		st.fmSrc, st.fmOut = src, mdFrontmatterMarkdown(src)
	}
	return st.fmOut
}
