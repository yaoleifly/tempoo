package app

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// TestHdcReplyFiles: the files a reply hands over are the deliverables it
// names whole — in code, in a block of their own, on a line of their own —
// whatever their names have in them; the source files it cites are not.
func TestHdcReplyFiles(t *testing.T) {
	cwd := t.TempDir()
	out := t.TempDir()
	mk := func(p string) string {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	pdf := mk(filepath.Join(out, "sponsor-deck", "Magpie 赞助合作方案 2026（11 月版）.pdf"))
	xlsx := mk(filepath.Join(out, "report (final).xlsx"))
	zip := mk(filepath.Join(out, "build.zip"))
	src := mk(filepath.Join(cwd, "src", "main.go"))
	notes := mk(filepath.Join(cwd, "notes.md"))
	_ = src
	_ = notes

	cases := []struct {
		name, text string
		want       []string
	}{
		{"inline code with spaces and Chinese", "更新后的 PDF 已经导出：\n\n`" + pdf + "`\n\n以后就用这一份。", []string{pdf}},
		{"fenced block of one path", "Here it is:\n\n```\n" + pdf + "\n```\n", []string{pdf}},
		{"bare line", "导出好了：\n" + xlsx + "。\n", []string{xlsx}},
		{"list item", "- " + zip + "\n- `" + xlsx + "`", []string{zip, xlsx}},
		{"source files stay links", "Changed `src/main.go` and `notes.md`.", nil},
		{"missing file", "`" + filepath.Join(out, "nope.pdf") + "`", nil},
		{"code block of many lines", "```\n" + pdf + "\n" + zip + "\n```", nil},
	}
	for _, tc := range cases {
		got := hdcReplyFiles(tc.text, cwd, "")
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}

	// The reply's own text links the path, so a click opens it too.
	linked, _ := hdcLinkFilePaths("`"+pdf+"`", cwd, "")
	if linked == "`"+pdf+"`" {
		t.Errorf("a path with spaces in code is not linked: %q", linked)
	}
}

// TestHdcSentFiles: the files `alma send` gave the user, read from the
// shell call as the agent wrote it.
func TestHdcSentFiles(t *testing.T) {
	call := func(cmd string) *herdr.ToolCall {
		return &herdr.ToolCall{Name: "Bash", Done: true, Input: map[string]any{"command": cmd}}
	}
	cases := []struct {
		cmd  string
		want []string
	}{
		{`alma send file "/Users/me/out/Magpie 赞助合作方案 2026（11 月版）.pdf" "更新后的版本"`, []string{"/Users/me/out/Magpie 赞助合作方案 2026（11 月版）.pdf"}},
		{`cd /tmp && ~/.local/bin/alma send photo '/tmp/a b.png'; alma send file /tmp/x\ y.zip`, []string{"/tmp/a b.png", "/tmp/x y.zip"}},
		{`alma send file --thread t1 /tmp/r.pdf`, []string{"/tmp/r.pdf"}},
		{`alma send file report.pdf`, nil},
		{`echo alma send file /tmp/r.pdf`, nil},
		{`alma mail send /tmp/r.pdf`, nil},
	}
	for _, tc := range cases {
		if got := hdcSentFiles(call(tc.cmd)); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.cmd, got, tc.want)
		}
	}
	if got := hdcSentCalls(call(`alma send widget "/tmp/w/sales.html" Q3 sales && alma send file /tmp/r.pdf`)); !reflect.DeepEqual(got, []hdcSent{
		{path: "/tmp/w/sales.html", widget: true, title: "Q3 sales"}, {path: "/tmp/r.pdf"},
	}) {
		t.Errorf("a widget and a file: got %+v", got)
	}
	failed := call(`alma send file /tmp/r.pdf`)
	failed.IsError = true
	if got := hdcSentFiles(failed); got != nil {
		t.Errorf("a failed send: got %q", got)
	}
}

// A Windows desktop viewing a Linux pane must keep the agent's slashes
// both when reading the CLI result and when falling back to the command.
// Where the command's output goes is no part of the widget's title.
func TestHdcSentTitleWithoutRedirections(t *testing.T) {
	for _, tc := range []struct{ cmd, title string }{
		{`alma send widget "/tmp/demo.html" "交互预览标题" 2>&1`, "交互预览标题"},
		{`alma send widget /tmp/demo.html Q3 sales >/dev/null 2>&1`, "Q3 sales"},
		{`alma send widget /tmp/demo.html Q3 sales > /tmp/out.log`, "Q3 sales"},
		{`alma send widget /tmp/demo.html Q3 sales &>>/tmp/out.log && echo ok`, "Q3 sales"},
		{`alma send widget /tmp/demo.html Q3 sales 2>&1 | tail -1`, "Q3 sales"},
		{`alma send widget /tmp/demo.html Q3 sales &`, "Q3 sales"},
		{`2>/dev/null alma send widget /tmp/demo.html Top 10 </dev/null`, "Top 10"},
		{`alma send widget /tmp/demo.html "A > B & C < D" "2">&1`, "A > B & C < D 2"},
	} {
		got := hdcSentCmd(&herdr.ToolCall{Name: "Bash", Input: map[string]any{"command": tc.cmd}})
		if want := []hdcSent{{path: "/tmp/demo.html", widget: true, title: tc.title}}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, want title %q", tc.cmd, got, tc.title)
		}
	}
}

func TestHdcSentRemoteWidgetPath(t *testing.T) {
	const path = "/home/demo/街区 A/shops.html"
	const cmd = `alma send widget "` + path + `" "Shops by area"`
	const result = "✅ Sent " + path + " to the user: their Alma chat draws it as a live widget.\n"
	for _, tc := range []struct{ name, cmd, result, title string }{
		{"both", cmd, result, "Shops by area"},
		{"command", cmd, "", "Shops by area"},
		{"output", `alma send widget "$PAGE"`, result, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			call := &herdr.ToolCall{ID: "c1", Name: "Bash", Done: true, Input: map[string]any{"command": tc.cmd}, Result: tc.result}
			got := hdcSentCalls(call)
			want := hdcSent{path: path, widget: true, title: tc.title, call: "c1"}
			if len(got) != 1 || got[0] != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
			if !got[0].usableIn(&hdcSel{Remote: true}) || !got[0].usableIn(&hdcSel{Machine: "linux"}) {
				t.Fatal("remote widget not shown")
			}
			if got[0].usableIn(&hdcSel{}) != filepath.IsAbs(path) {
				t.Fatal("a local widget must have a native absolute path")
			}
		})
	}
}

// TestHdcSentFromOutput: the CLI's "✅ Sent <path> …" lines say what was
// sent when the command line can't: "$F", $(pwd), a relative path after cd,
// a heredoc whose page has an apostrophe. Every widget RRR's agent sent
// that way said "Sent" and drew nothing (#936).
func TestHdcSentFromOutput(t *testing.T) {
	widget := func(p string) string {
		return "✅ Sent " + p + " to the user: their Alma chat draws it as a live widget.\n"
	}
	call := func(id, cmd, out string) *herdr.ToolCall {
		return &herdr.ToolCall{ID: id, Name: "Bash", Done: true, HasResult: true, Input: map[string]any{"command": cmd}, Result: out}
	}
	for _, tc := range []struct{ cmd, path string }{
		{`F=/tmp/w10.html; cp /tmp/w2.html "$F" && alma send widget "$F"`, "/tmp/w10.html"},
		{`cd /tmp/ww && alma send widget "$(pwd)/chart.html"`, "/tmp/ww/chart.html"},
		{"cat > /tmp/c.html <<'EOF'\n<p>Don't panic</p>\nEOF\nalma send widget /tmp/c.html Chart", "/tmp/c.html"},
	} {
		got := hdcSentCalls(call("c1", tc.cmd, widget(tc.path)))
		if len(got) != 1 || got[0].path != tc.path || !got[0].widget || got[0].call != "c1" {
			t.Errorf("%s: got %+v", tc.cmd, got)
		}
	}
	// The title still comes from the command line when it names the file.
	got := hdcSentCalls(call("c2", `alma send widget /tmp/w/s.html Q3 sales && alma send file /tmp/r.pdf`,
		widget("/tmp/w/s.html")+"✅ Sent /tmp/r.pdf to the user: it shows in their Alma chat as a file they can open.\n"))
	if !reflect.DeepEqual(got, []hdcSent{{path: "/tmp/w/s.html", widget: true, title: "Q3 sales", call: "c2"}, {path: "/tmp/r.pdf", call: "c2"}}) {
		t.Errorf("a widget and a file: got %+v", got)
	}
	// Sent, then a later step of the same command failed: it was still sent.
	failed := call("c3", `alma send widget "$F" && false`, widget("/tmp/x.html"))
	failed.IsError = true
	if got := hdcSentCalls(failed); len(got) != 1 || got[0].path != "/tmp/x.html" {
		t.Errorf("sent before a failure: got %+v", got)
	}
	// The same file sent by two calls is two widgets.
	a, b := hdcSentCalls(call("c4", `alma send widget /tmp/w.html`, widget("/tmp/w.html"))), hdcSentCalls(call("c5", `alma send widget /tmp/w.html`, widget("/tmp/w.html")))
	if len(a) != 1 || len(b) != 1 || a[0].call == b[0].call {
		t.Errorf("one file, two sends: %+v %+v", a, b)
	}
	// An older CLI printed the bare name: the command line still counts.
	if got := hdcSentFiles(call("c6", `alma send file /tmp/r.pdf`, "✅ Sent r.pdf to the user: it shows in their Alma chat as a file they can open.\n")); !reflect.DeepEqual(got, []string{"/tmp/r.pdf"}) {
		t.Errorf("older CLI: got %q", got)
	}
	// Not finished: nothing yet.
	if got := hdcSentCalls(&herdr.ToolCall{Name: "Bash", Result: widget("/tmp/x.html")}); got != nil {
		t.Errorf("unfinished call: got %+v", got)
	}
}
