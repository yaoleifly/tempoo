package herdr

import (
	"slices"
	"testing"
)

func TestPlainPrompt(t *testing.T) {
	const mark = "\u200b"
	for _, c := range []struct{ name, in, want string }{
		{"a message with lines under a number", "!766\n\n文本\n文本", mark + "!766\n\n文本\n文本"},
		{"a number alone", "!766", mark + "!766"},
		{"Chinese after it", "!重要：先看日志", mark + "!重要：先看日志"},
		{"several lines, a word first", "!important\nread this", mark + "!important\nread this"},
		{"only marks", "!!!", mark + "!!!"},
		{"one mark", "!", mark + "!"},
		{"spaces in front", "  \n!766 a", mark + "!766 a"},
		{"a markdown picture", "![shot](a.png)", "![shot](a.png)"},
		{"a command", "!git status", "!git status"},
		{"a command after a space", "! ls -la", "! ls -la"},
		{"a command kept out of the context", "!!npm test", "!!npm test"},
		{"a path", "!./run.sh", "!./run.sh"},
		{"a command with a line end", "!git status\n", "!git status\n"},
		{"code on several lines", "$ a\nb", mark + "$ a\nb"},
		{"code on one line", "$ 1+1", "$ 1+1"},
		{"a price", "$5\nfor two", "$5\nfor two"},
		{"a variable", "$HOME\nis where", "$HOME\nis where"},
		{"a mark inside", "hi !766\nx", "hi !766\nx"},
		{"a slash command", "/compact", "/compact"},
		{"nothing", "", ""},
	} {
		got := PlainPrompt(c.in)
		if got != c.want {
			t.Errorf("%s: PlainPrompt(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
		if again := PlainPrompt(got); again != got {
			t.Errorf("%s: twice gives %q, want %q", c.name, again, got)
		}
	}
}

// The box is still known by what it holds, whether the screen shows the mark
// or not.
func TestSubmitCompactLeavesTheMarkOut(t *testing.T) {
	if a, b := submitCompact("\u200b!766\n文本"), submitCompact("!766 文本"); !slices.Equal(a, b) {
		t.Errorf("submitCompact = %v and %v, want the same", a, b)
	}
}
