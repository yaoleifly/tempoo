package app

import (
	"encoding/json"
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// The table is origin's shared/lib/noOutputReply.test.ts.
func TestN4NoOutputSentinel(t *testing.T) {
	for _, s := range []string{
		"(no output)", "（无输出）", "(无输出)", "（無輸出）", "(出力なし)", "(No Output)",
		`"(no output)"`, "**（无输出）**", "`(no output)`", "无输出", "Nothing to report.",
		"巡检完了，没什么新的。\n\n（无输出）",
		"I'll check the Slack tabs first.\n(no output)",
		"磁盘已满，只剩 197MB，我先清理空间，再让它继续干活。 (no output)",
		"(no output京)", "(no output dying)", "(no output Discussion)", "（无输出了）",
	} {
		if !n4IsNoOutputSentinel(s) {
			t.Errorf("not silence: %q", s)
		}
	}
	for _, s := range []string{
		"", "   ", "这个命令无输出，所以我换了一种方式查。", "无需重复操作，三分钟已到。",
		"The build ran with no output errors.", "（无输出）之后我又查了一遍，发现 3 条新消息。",
		"The linter is clean (no output from eslint)",
	} {
		if n4IsNoOutputSentinel(s) {
			t.Errorf("silence: %q", s)
		}
	}
}

// The checks by hand answer as noOutputReply.ts's regexps do, whatever the
// text: its own examples, and texts put together at random from the pieces
// that matter to either.
func TestN4NoOutputMatchesTheRegexps(t *testing.T) {
	const words = `(?:no output|nothing to report|无输出|無輸出|没有输出|沒有輸出|无内容|出力なし)`
	const lead, trail = `[\s"'` + "`" + `*_“”「」『』]*`, `[\s"'` + "`" + `*_“”「」『』。.]*`
	bare := regexp.MustCompile(`(?i)^` + lead + words + trail + `$`)
	tail := regexp.MustCompile(`(?i)[(（]\s*` + words + `\s*[)）]` + trail + `$`)
	stray := regexp.MustCompile(`(?i)^` + lead + `[(（]\s*` + words + `[^()（）\n]{0,16}[)）]` + trail + `$`)
	check := func(s string) {
		t.Helper()
		x := strings.TrimSpace(s)
		whole := x != "" && (bare.MatchString(x) || stray.MatchString(x))
		if got := n4IsWholeNoOutputSentinel(s); got != whole {
			t.Fatalf("whole %q: %v, the regexps say %v", s, got, whole)
		}
		if got, want := n4IsNoOutputSentinel(s), whole || x != "" && tail.MatchString(x); got != want {
			t.Fatalf("any %q: %v, the regexps say %v", s, got, want)
		}
	}
	pieces := append([]string{"(", "（", ")", "）", "(", ")", " ", "\n", "\t", "\v", "\u00a0", "\u3000", "。", ".", "*", "“", "」", "\"", "x", "京",
		"é", "\xff", "\xe6\x97", "no", "output", "NO OUTPUT", "No Output", "Nothing To Report", "无", "输出", strings.Repeat("y", 14), strings.Repeat("京", 16)},
		n4NoOutputWordList...)
	r := rand.New(rand.NewPCG(1, 2))
	yes := 0
	for range 200_000 {
		var b strings.Builder
		for range 1 + r.IntN(7) {
			b.WriteString(pieces[r.IntN(len(pieces))])
		}
		check(b.String())
		if n4IsNoOutputSentinel(b.String()) {
			yes++
		}
	}
	if yes < 1000 {
		t.Fatalf("only %d of the texts are the sentinel: the pieces no longer test it", yes)
	}
}

func TestN4NoOutputNotice(t *testing.T) {
	mk := func(role, text, meta string) *api.Message {
		var m api.Message
		raw := `{"id":"m","message":{"id":"m","role":"` + role + `","parts":[{"type":"text","text":` + string(must(json.Marshal(text))) + `}]},"metadata":` + meta + `}`
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		return &m
	}
	for _, c := range []struct {
		m    *api.Message
		want bool
	}{
		{mk("assistant", "（无输出）", `{"personal":{"type":"message"}}`), true},
		{mk("assistant", "（无输出）", `{"personal":{"type":"routine"}}`), true},
		{mk("assistant", "（无输出）", `{}`), false},
		{mk("user", "(no output)", `{"personal":{}}`), false},
		{mk("assistant", "Three things happened today.", `{"personal":{"type":"message"}}`), false},
	} {
		if got := n4IsNoOutputNotice(c.m); got != c.want {
			t.Errorf("%q %s: %v", c.m.Message.Parts[0].Text, c.m.Role(), got)
		}
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}
