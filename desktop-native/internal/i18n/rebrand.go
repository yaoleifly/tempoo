package i18n

import "strings"

// rebrandAlma replaces whole-word "Alma" brand occurrences in translated UI copy
// with "Tempoo" while preserving lowercase technical identifiers (alma-server,
// alma.now, alma CLI) and words containing "Alma" as a substring.
func rebrandAlma(s string) string {
	if !strings.Contains(s, "Alma") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := 0; i < len(s); {
		idx := strings.Index(s[i:], "Alma")
		if idx < 0 {
			b.WriteString(s[i:])
			break
		}
		pos := i + idx
		end := pos + len("Alma")
		prevOK := pos == 0 || !isASCIITokenChar(s[pos-1])
		nextOK := end == len(s) || !isASCIITokenChar(s[end])
		b.WriteString(s[i:pos])
		if prevOK && nextOK {
			b.WriteString("Tempoo")
		} else {
			b.WriteString("Alma")
		}
		i = end
	}
	return b.String()
}

func isASCIITokenChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
}
