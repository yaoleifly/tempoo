package skills

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// A SKILL.md frontmatter that YAML refuses only because a plain value holds
// ": " (`description: … Trigger: a, b`) is read the way its writer meant:
// that value, quoted. People write them by hand (alma-releases#674), and
// skill extraction wrote them (#730), where the save then failed and left
// the file behind. electron/skills/frontmatter-repair.ts is the same.

var (
	fmTopKey       = lazyre.New(`^([A-Za-z_][\w.-]*):[ \t]+(\S.*)$`)
	fmContinuation = lazyre.New(`^[ \t]+\S`)
	fmListItem     = lazyre.New(`^[ \t]*-([ \t]|$)`)
	fmNotPlain     = lazyre.New("^[\"'|>\\[{&*!%@`#]")
	fmBlock        = lazyre.New(`^---\r?\n([\s\S]*?)\r?\n---(\r?\n|$)`)
)

func needsQuotes(v string) bool {
	return !fmNotPlain.MatchString(v) && (strings.Contains(v, ": ") || strings.HasSuffix(v, ":"))
}

func jsonString(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(b.String(), "\n")
}

// repairFrontmatter quotes each top-level plain value holding ": " (its
// indented continuation lines folded in, as YAML folds them); ok is false
// when there is none to quote.
func repairFrontmatter(src string) (string, bool) {
	lines := strings.Split(src, "\n")
	out := make([]string, 0, len(lines))
	changed := false
	for i := 0; i < len(lines); i++ {
		m := fmTopKey.FindStringSubmatch(lines[i])
		if m == nil {
			out = append(out, lines[i])
			continue
		}
		value := strings.TrimSpace(m[2])
		j := i + 1
		for j < len(lines) && fmContinuation.MatchString(lines[j]) && !fmListItem.MatchString(lines[j]) {
			value += " " + strings.TrimSpace(lines[j])
			j++
		}
		if !needsQuotes(value) {
			out = append(out, lines[i])
			continue
		}
		out = append(out, m[1]+": "+jsonString(value))
		changed = true
		i = j - 1
	}
	return strings.Join(out, "\n"), changed
}

// parseFrontmatter is parseYAML, or of the repair when only that reads.
func parseFrontmatter(src string) (any, error) {
	v, err := parseYAML(src)
	if err == nil {
		return v, nil
	}
	fixed, ok := repairFrontmatter(src)
	if !ok {
		return nil, err
	}
	if v, err2 := parseYAML(fixed); err2 == nil {
		return v, nil
	}
	return nil, err
}

// SanitizeSkillMd is a SKILL.md about to be written, with a frontmatter
// YAML reads as is.
func SanitizeSkillMd(content string) string {
	m := fmBlock.FindStringSubmatchIndex(content)
	if m == nil {
		return content
	}
	src := strings.ReplaceAll(content[m[2]:m[3]], "\r\n", "\n")
	if _, err := parseYAML(src); err == nil {
		return content
	}
	fixed, ok := repairFrontmatter(src)
	if !ok {
		return content
	}
	if _, err := parseYAML(fixed); err != nil {
		return content
	}
	return "---\n" + fixed + "\n---" + content[m[4]:m[5]] + content[m[1]:]
}
