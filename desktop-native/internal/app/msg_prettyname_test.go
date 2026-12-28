package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestMsgPrettyNameKeepsTitles(t *testing.T) {
	cases := map[string]string{
		"mcp_list-files": "mcp list files",
		"scp -o BatchMode=yes C:\\work\\km204-tls-visualizer.html gpu-machine:/data/ag": "scp -o BatchMode=yes C:\\work\\km204-tls-visualizer.html gpu-machine:/data/ag",
		"Run update\n  steps": "Run update steps",
	}
	for in, want := range cases {
		if got := msgPrettyName(in); got != want {
			t.Errorf("msgPrettyName(%q) = %q, want %q", in, got, want)
		}
	}
	if msgLongVerb("Ran") || !msgLongVerb("scp -o BatchMode=yes C:\\work\\km204") {
		t.Error("msgLongVerb misjudged")
	}
}

// An ACP call titled with its whole command line stays inside the column
// (Discord: watsonldac).
func TestMsgToolRowLongTitleFits(t *testing.T) {
	a := New()
	p := theme.Light()
	verb := msgPrettyName("scp -o BatchMode=yes C:\\Users\\me\\Downloads\\km204-tls-visualizer.html gpu-machine:/data/agent-zero-caddy/www/km204-tls/index.html; if ($LASTEXITCODE -ne 0) { exit 1 }")
	const w = 320
	view := func(c *ui.Context) {
		ui.Column(c).Width(w).Padding(16).Background(p.Background).Children(func() {
			a.msgToolRow(c, p, msgRowLabel{verb: verb}, false)
			a.msgLabel(c, p, "Used", verb, p.Foreground, false)
		})
	}
	tt := ui.NewTester(view, 480, 120)
	tt.Frame()
	for _, s := range []string{verb, "Used " + verb} {
		r, ok := tt.Find(s)
		if !ok {
			continue
		}
		if r.X+r.W > w-16+0.5 {
			t.Errorf("%.40q… ends at x=%.1f, past the column's %d", s, r.X+r.W, w-16)
		}
	}
	if _, ok := tt.Find(verb); !ok {
		t.Fatalf("row text not found; texts: %q", tt.Texts())
	}
}

func TestMsgOneLineIsFieldsJoined(t *testing.T) {
	for _, s := range []string{"", " ", "a", "a b", " a b ", "a  b", "a\tb", "a\n\n  b c\r\nd", "a \n", "é\u00a0\u3000ü  x", "scp -o  A b\n", "a b\tc d  e"} {
		if got, want := msgOneLine(s), strings.Join(strings.Fields(s), " "); got != want {
			t.Errorf("%q: %q, want %q", s, got, want)
		}
	}
	one := "ssh -o ControlPath=none build ls"
	if n := testing.AllocsPerRun(20, func() { msgOneLine(one) }); n > 0 {
		t.Errorf("a title on one line allocates %v times", n)
	}
	long := strings.Repeat("é", 200) + " x"
	if got := msgPrettyName(long); got != strings.Repeat("é", 150) {
		t.Errorf("a long title is cut to %d bytes", len(got))
	}
}
