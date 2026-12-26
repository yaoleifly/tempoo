package soulgrow

import (
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	// marker starts the only part of SOUL.md that changes by itself. What is
	// above it is who the person made it, and is never touched.
	marker = "## Evolved Traits"
	// maxTraits is the cap `alma soul append-trait` keeps (bin/alma).
	maxTraits = 15
	// maxTraitRunes keeps a trait one sentence: it is read with every turn.
	maxTraitRunes = 200
)

var traitRE = lazyre.New(`^- \[(\d{4}-\d{2}-\d{2})\] (.+)$`)

// trait is one line of the evolved section.
type trait struct {
	line int // index into the file's lines
	day  string
	text string
}

// soulDoc is SOUL.md split at its evolved section.
type soulDoc struct {
	lines      []string
	eol        string
	start, end int // the section's lines: the marker, and one past its last; start < 0 for none
	traits     []trait
}

func parseSoul(raw string) *soulDoc {
	d := &soulDoc{eol: "\n", start: -1}
	if strings.Contains(raw, "\r\n") {
		d.eol = "\r\n"
		raw = strings.ReplaceAll(raw, "\r\n", "\n")
	}
	d.lines = strings.Split(raw, "\n")
	for i, l := range d.lines {
		if d.start < 0 {
			if strings.TrimSpace(l) == marker {
				d.start, d.end = i, len(d.lines)
			}
			continue
		}
		if strings.HasPrefix(l, "# ") || strings.HasPrefix(l, "## ") {
			d.end = i
			break
		}
		if m := traitRE.FindStringSubmatch(strings.TrimRight(l, " \t")); m != nil {
			d.traits = append(d.traits, trait{line: i, day: m[1], text: m[2]})
		}
	}
	return d
}

// lastDay is the newest trait's day, "" for none.
func (d *soulDoc) lastDay() string {
	day := ""
	for _, t := range d.traits {
		if t.day > day {
			day = t.day
		}
	}
	return day
}

// with is the file with text added on day. replaces (1-based, 0 for none) is
// the trait it takes the place of; over the cap, the oldest goes.
func (d *soulDoc) with(text, day string, replaces int) (out, replaced string) {
	drop := map[int]bool{}
	if replaces >= 1 && replaces <= len(d.traits) {
		t := d.traits[replaces-1]
		drop[t.line], replaced = true, t.text
	}
	for left, i := len(d.traits)-len(drop), 0; left >= maxTraits && i < len(d.traits); i++ {
		if !drop[d.traits[i].line] {
			drop[d.traits[i].line] = true
			left--
		}
	}
	entry := "- [" + day + "] " + text
	if d.start < 0 {
		body := strings.TrimRight(strings.Join(d.lines, d.eol), " \t\r\n")
		return body + d.eol + d.eol + marker + d.eol + entry + d.eol, replaced
	}
	var ls []string
	for i := 0; i < d.end; i++ {
		if !drop[i] {
			ls = append(ls, d.lines[i])
		}
	}
	for len(ls) > 0 && strings.TrimSpace(ls[len(ls)-1]) == "" {
		ls = ls[:len(ls)-1]
	}
	ls = append(ls, entry)
	if d.end < len(d.lines) {
		ls = append(append(ls, ""), d.lines[d.end:]...)
	} else {
		ls = append(ls, "")
	}
	return strings.Join(ls, d.eol), replaced
}

// cleanTrait is the model's sentence as it may stand in SOUL.md, "" where it
// may not: the line goes into every later prompt, so nothing that reads as
// markup, a link or a command gets in.
func cleanTrait(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "- ")
	if m := traitRE.FindStringSubmatch("- " + s); m != nil {
		s = m[2]
	}
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > maxTraitRunes || strings.HasPrefix(s, "#") {
		return ""
	}
	if strings.ContainsAny(s, "`<>{}") || strings.Contains(s, "://") || strings.Contains(s, "${") {
		return ""
	}
	for _, r := range s {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ""
		}
	}
	return s
}

// sameTrait reports whether text says word for word what a trait here says.
func (d *soulDoc) sameTrait(text string) bool {
	norm := func(s string) string { return strings.ToLower(strings.TrimRight(strings.TrimSpace(s), ".。!！")) }
	for _, t := range d.traits {
		if norm(t.text) == norm(text) {
			return true
		}
	}
	return false
}

// writeSoul puts text into the file path names, through a link if it is one,
// whole or not at all.
func writeSoul(path, text string) error {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		path = p
	}
	mode := os.FileMode(0o644)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".SOUL-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.WriteString(text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, mode)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func dayOf(t time.Time) string { return t.Format("2006-01-02") }
