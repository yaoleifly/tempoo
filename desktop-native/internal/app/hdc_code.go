package app

// CodeBlock's highlighting: shiki with one-light / one-dark-pro, as the
// artifacts tokenizer colours it (artTokenize, artCodeLight/Dark), its
// spans cached on the block until the code, language or theme changes.

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// hdcCodeSize is text-sm in the 13px root.
const hdcCodeSize = 11.375

type hdcCodeKey struct{}

type hdcCodeCache struct {
	code, lang string
	dark, ok   bool
	x2gen      int // x2_codetheme.go
	blocks     []hdcCodeBlock
}

// hdcBlockLines is how many lines of code or of a diff one text holds. A
// frame builds, compares and lays out every text of an opened card, on the
// screen or not, so a line each made a long file cost more than the frame
// (postmortem/592).
const hdcBlockLines = 64

// hdcCodeBlock is a few lines of code as one text.
type hdcCodeBlock struct {
	spans []ui.Span
	lines int
}

// hdcCodeBlocks is code as coloured spans, kept on e.
func hdcCodeBlocks(e ui.Element, code, lang string, dark bool) []hdcCodeBlock {
	cc := ui.Local(e, hdcCodeKey{}, func() hdcCodeCache { return hdcCodeCache{} })
	if cc.ok && cc.code == code && cc.lang == lang && cc.dark == dark && cc.x2gen == x2CodeGen(dark) {
		return cc.blocks
	}
	pal := x2CodePal(dark) // x2_codetheme.go: the base46 scheme's colours
	toks := artTokenize(editor.LanguageNamed(lang), code)
	if hdcShellLang(lang) {
		for i := range toks {
			toks[i] = hdcShellRoles(toks[i])
		}
	}
	blocks := make([]hdcCodeBlock, 0, len(toks)/hdcBlockLines+1)
	for from := 0; from < len(toks); from += hdcBlockLines {
		part := toks[from:min(from+hdcBlockLines, len(toks))]
		n := len(part)
		for _, runs := range part {
			n += len(runs)
		}
		spans := make([]ui.Span, 0, n)
		for i, runs := range part {
			if i > 0 {
				spans = append(spans, ui.Span{Text: "\n"})
			}
			for _, r := range runs {
				spans = append(spans, ui.Span{Text: r.text, Color: pal[r.role], Italic: r.role == artRComment})
			}
		}
		blocks = append(blocks, hdcCodeBlock{spans, len(part)})
	}
	cc.code, cc.lang, cc.dark, cc.ok, cc.blocks = code, lang, dark, true, blocks
	cc.x2gen = x2CodeGen(dark)
	return blocks
}

type hdcDiffKey struct{}

// hdcDiffRun is neighbouring lines of a diff with the same mark.
type hdcDiffRun struct {
	op         byte
	lines      int
	nums, text string
}

type hdcDiffCache struct {
	old, new string
	ok       bool
	runs     []hdcDiffRun
}

// hdcDiffRuns is the change's lines, kept on e: comparing the two texts
// takes a table of their lines, too much for every frame.
func hdcDiffRuns(e ui.Element, oldS, newS string) []hdcDiffRun {
	dc := ui.Local(e, hdcDiffKey{}, func() hdcDiffCache { return hdcDiffCache{} })
	if dc.ok && dc.old == oldS && dc.new == newS {
		return dc.runs
	}
	dc.old, dc.new, dc.ok, dc.runs = oldS, newS, true, hdcDiffRunsOf(msgLineDiff(oldS, newS))
	return dc.runs
}

func hdcDiffRunsOf(lines []msgDiffLine) []hdcDiffRun {
	var out []hdcDiffRun
	var nums, text strings.Builder
	for i := 0; i < len(lines); {
		op, from := lines[i].op, i
		nums.Reset()
		text.Reset()
		for ; i < len(lines) && lines[i].op == op && i-from < hdcBlockLines; i++ {
			l, mark, num := lines[i], " ", lines[i].new
			switch op {
			case '-':
				mark, num = "-", l.old
			case '+':
				mark = "+"
			}
			if i > from {
				nums.WriteByte('\n')
				text.WriteByte('\n')
			}
			nums.WriteString(strconv.Itoa(num) + " " + mark)
			text.WriteString(l.text)
		}
		out = append(out, hdcDiffRun{op, i - from, nums.String(), text.String()})
	}
	return out
}

func hdcShellLang(lang string) bool {
	switch strings.ToLower(lang) {
	case "bash", "sh", "shell", "zsh", "console", "shellscript":
		return true
	}
	return false
}

// hdcShellRoles is shiki's shellscript grammar on one line: a command's
// name as a function, an option (-n) as a constant, an argument as an
// unquoted string, a $variable as a variable;
// strings, comments and operators stay as tokenized.
func hdcShellRoles(runs []artTok) []artTok {
	out := make([]artTok, 0, len(runs))
	cmd := true
	for _, r := range runs {
		switch r.role {
		case artRString, artRComment, artREscape:
			out = append(out, r)
			cmd = false
			continue
		}
		t := r.text
		for t != "" {
			n := strings.IndexAny(t, " \t|&;()")
			if n == 0 {
				// Separators: spaces stay plain; |, &, ; and ( start a command.
				j := 0
				for j < len(t) && strings.IndexByte(" \t|&;()", t[j]) >= 0 {
					if t[j] != ' ' && t[j] != '\t' {
						cmd = true
					}
					j++
				}
				out = append(out, artTok{t[:j], artRText})
				t = t[j:]
				continue
			}
			if n < 0 {
				n = len(t)
			}
			w, role := t[:n], artRText
			switch {
			case cmd && !strings.Contains(w, "="):
				role, cmd = artRFunction, false
			case strings.HasPrefix(w, "-"):
				role = artRNumber
			case strings.HasPrefix(w, "$"):
				role = artRVariable
			case !strings.Contains(w, "="):
				role = artRString // an argument: string.unquoted
			}
			out = append(out, artTok{w, role})
			t = t[n:]
		}
	}
	return out
}
