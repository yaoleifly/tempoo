package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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
		{path: "/tmp/w/sales.html", widget: true, caption: "Q3 sales"}, {path: "/tmp/r.pdf"},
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
		if want := []hdcSent{{path: "/tmp/demo.html", widget: true, caption: tc.title}}; !reflect.DeepEqual(got, want) {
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
			want := hdcSent{path: path, widget: true, caption: tc.title, call: "c1"}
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

// TestHdcSentCaption: what the agent said a file is, from the line the CLI
// prints after the one naming it, or from the command when a CLI from
// before captions printed none.
func TestHdcSentCaption(t *testing.T) {
	file := func(p string) string {
		return "✅ Sent " + p + " to the user: it shows in their Alma chat as a file they can open."
	}
	for _, tc := range []struct{ name, cmd, out, want string }{
		{"printed", `alma send file "$F" "$NOTE"`, file("/tmp/r.pdf") + "\nCaption: 第三季度销售，按地区分\n", "第三季度销售，按地区分"},
		{"printed, CRLF", `alma send file "$F"`, file("/tmp/r.pdf") + "\r\nCaption: Q3 sales\r\ndone\r\n", "Q3 sales"},
		{"printed wins", `alma send file /tmp/r.pdf "a   b"`, file("/tmp/r.pdf") + "\nCaption: a b", "a b"},
		{"not right after", `alma send file "$F"`, file("/tmp/r.pdf") + "\n\nCaption: another tool's", ""},
		{"older CLI", `alma send file /tmp/r.pdf Q3 sales 2>&1`, file("/tmp/r.pdf") + "\n", "Q3 sales"},
		{"older CLI, a variable", `alma send file /tmp/r.pdf "$NOTE"`, file("/tmp/r.pdf") + "\n", ""},
		{"older CLI, a price", `alma send file /tmp/r.pdf 'Costs $5 a month'`, file("/tmp/r.pdf") + "\n", "Costs $5 a month"},
		{"command, flag first", `alma send file --caption "Q3 sales" /tmp/r.pdf`, "", "Q3 sales"},
		{"command, flag last", `alma send photo /tmp/r.pdf --caption "Q3 sales" && ls`, "", "Q3 sales"},
		{"command, other flags", `alma send file /tmp/r.pdf --thread t1 Q3 sales --id x`, "", "Q3 sales"},
		{"none", `alma send file /tmp/r.pdf`, "", ""},
	} {
		got := hdcSentCalls(&herdr.ToolCall{ID: "c", Name: "Bash", Done: true, Input: map[string]any{"command": tc.cmd}, Result: tc.out})
		if want := []hdcSent{{path: "/tmp/r.pdf", caption: tc.want, call: "c"}}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, want)
		}
	}
	// One file sent twice by one command: each send keeps its own.
	got := hdcSentCalls(&herdr.ToolCall{ID: "c", Name: "Bash", Done: true, Result: file("/tmp/r.pdf") + "\n" + file("/tmp/r.pdf") + "\n",
		Input: map[string]any{"command": `alma send file /tmp/r.pdf first; alma send file /tmp/r.pdf second`}})
	if len(got) != 2 || got[0].caption != "first" || got[1].caption != "second" {
		t.Errorf("sent twice: got %+v", got)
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
	if !reflect.DeepEqual(got, []hdcSent{{path: "/tmp/w/s.html", widget: true, caption: "Q3 sales", call: "c2"}, {path: "/tmp/r.pdf", call: "c2"}}) {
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

// TestHdcSentRemoteFilesAndVideos: videos and non-image files sent via
// `alma send video|file` on a remote pane (including CRLF agy output and
// cross-OS Windows/POSIX paths) are recognized, usable on remote panes,
// routed via /api/herdr/sent (or /api/herdr/machine/read), and downloadable.
func TestHdcSentRemoteFilesAndVideos(t *testing.T) {
	const (
		vidA = "/tmp/breeze_ref/v4_ichor_soviet/ichor_promo_A_35mm_soviet_ichor.mp4"
		vidB = "/tmp/breeze_ref/v4_ichor_soviet/ichor_promo_B_crimson_gold_ichor.mp4"
		winF = `C:\Users\me\Videos\promo.mp4`
	)
	out := "Command exited with code 0.\n\nCommand output:\n" +
		"✅ Sent " + vidA + " to the user: it shows in their Alma chat as a file they can open.\r\n" +
		"✅ Sent " + vidB + " to the user: it shows in their Alma chat as a file they can open.\r\n"
	call := &herdr.ToolCall{
		ID:        "agy:1654:0",
		Name:      "Bash",
		Done:      true,
		HasResult: true,
		Input: map[string]any{
			"command": `alma send video "` + vidA + `" "版本 A" && alma send video "` + vidB + `" "版本 B"`,
		},
		Result: out,
	}
	got := hdcSentCalls(call)
	want := []hdcSent{
		{path: vidA, caption: "版本 A", call: "agy:1654:0"},
		{path: vidB, caption: "版本 B", call: "agy:1654:0"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	remoteSel := &hdcSel{HostID: "hq", HostName: "hq", Remote: true, Pane: herdr.ChatPane{ID: "hc:t1kc"}}
	machSel := &hdcSel{HostID: "hq", Machine: "linux-box", Pane: herdr.ChatPane{ID: "hc:t1kc"}}
	for _, s := range got {
		if !s.usableIn(remoteSel) || !s.usableIn(machSel) {
			t.Fatalf("%s should be usable on remote/machine panes", s.path)
		}
		if !cvIsVideo("", s.path) {
			t.Fatalf("%s should be detected as video", s.path)
		}
	}

	// Cross-OS Windows path from a remote Windows host.
	winCall := &herdr.ToolCall{
		ID:        "c-win",
		Name:      "Bash",
		Done:      true,
		HasResult: true,
		Input:     map[string]any{"command": `alma send video "` + winF + `"`},
		Result:    "✅ Sent " + winF + " to the user: it shows in their Alma chat as a file they can open.\r\n",
	}
	winGot := hdcSentCalls(winCall)
	if len(winGot) != 1 || winGot[0].path != winF {
		t.Fatalf("windows path: got %+v", winGot)
	}
	if !winGot[0].usableIn(remoteSel) {
		t.Fatal("windows path should be usable on a remote pane")
	}
	if hdcDirName(winF) != `C:\Users\me\Videos` || hdcDirName(vidA) != "/tmp/breeze_ref/v4_ichor_soviet" || hdcDirName("/a.pdf") != "/" {
		t.Fatalf("hdcDirName mismatch: win=%q posix=%q root=%q", hdcDirName(winF), hdcDirName(vidA), hdcDirName("/a.pdf"))
	}

	// Sent route + remote download via /api/herdr/sent.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/herdr/sent" || r.URL.Query().Get("pane") != "hc:t1kc" || r.URL.Query().Get("path") != vidA {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("mp4-bytes"))
	}))
	t.Cleanup(srv.Close)
	remoteSel.Backend = herdr.NewChatBackend("hq", srv.URL)
	machSel.Backend = herdr.NewChatBackend("hq", srv.URL)

	if u := hdcSentURL(remoteSel, vidA); !strings.Contains(u, "/api/herdr/sent?pane=hc%3At1kc&path=") {
		t.Fatalf("remote hdcSentURL = %q", u)
	}
	if u := hdcSentURL(machSel, vidA); !strings.Contains(u, "/api/herdr/machine/read?") || !strings.Contains(u, "machine=linux-box") {
		t.Fatalf("machine hdcSentURL = %q", u)
	}
	a := &App{ctx: context.Background()}
	localCopy, err := a.hdcSentDownload(remoteSel, vidA)
	if err != nil {
		t.Fatalf("hdcSentDownload: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(localCopy)) })
	if filepath.Base(localCopy) != "ichor_promo_A_35mm_soviet_ichor.mp4" {
		t.Fatalf("local copy name = %q", localCopy)
	}
	b, err := os.ReadFile(localCopy)
	if err != nil || string(b) != "mp4-bytes" {
		t.Fatalf("downloaded bytes = %q, err=%v", string(b), err)
	}
}
