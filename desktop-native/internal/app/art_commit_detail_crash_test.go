package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

const artCrashLarge = "chore: vendor generated files"

// artCrashRepo builds a repository whose commits carry what real ones do:
// a Chinese subject and body, tabs, CRLF, a very long line, binaries,
// renames, a mode change, a symlink, a deletion, a quoted (non-ASCII)
// path, no newline at EOF, a merge, and a large commit: a 3000-line
// file, a megabyte-long minified line and hundreds of files.
func artCrashRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=james", "GIT_AUTHOR_EMAIL=james@example.com",
			"GIT_COMMITTER_NAME=james", "GIT_COMMITTER_EMAIL=james@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	write := func(name, body string) {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "main")
	run("config", "core.quotepath", "true")
	write("README.md", "# demo\n")
	write("old.txt", "keep\nme\n")
	write("gone.txt", "bye\n")
	write("notes.sql", "-- one\n-- two\n")
	run("add", "-A")
	run("commit", "-q", "-m", "init")

	run("checkout", "-q", "-b", "side")
	write("side.txt", "side\n")
	run("add", "-A")
	run("commit", "-q", "-m", "side work")
	run("checkout", "-q", "main")

	write("Makefile", "dev:\n\tgo run ./cmd/dev --worktree $(WT)\n\t@echo \"编译启动 🚀\"\n")
	write("scripts/dev.sh", "#!/bin/sh\n# 支持多工作树\nfor wt in $(git worktree list --porcelain | awk '/^worktree/{print $2}'); do\n\techo \"$wt\"\ndone\n")
	write("cmd/dev/main.go", "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"多工作树 👍🏽 dev/local\") // 注释\n\ts := `raw\nstring`\n\t_ = s\n}\n")
	write("crlf.ts", "const a = '中文';\r\nconst b = \"x\";\r\n")
	write("long.js", "var x = \""+strings.Repeat("长行abc", 3000)+"\";\n")
	write("no-eol.json", "{\"k\": \"值\"}")
	write("文档/说明.md", "# 说明\n\n- 一\n- 二 🎉\n")
	write("img.bin", "\x00\x01\x02PNG\x00\xff")
	write("empty.txt", "")
	write(".env.local", "KEY=\"a=b\"\n")
	write("weird name (1).yaml", "a: [1, 2]\n# 😀\n")
	os.Symlink("cmd/dev/main.go", filepath.Join(dir, "link.go"))
	os.Chmod(filepath.Join(dir, "README.md"), 0o755)
	os.MkdirAll(filepath.Join(dir, "renamed"), 0o755)
	run("mv", "old.txt", "renamed/new.txt")
	run("rm", "-q", "gone.txt", "notes.sql") // a hunk of "--- one" lines only
	run("add", "-A")
	run("commit", "-q", "-m", "feat(dev): 支持多工作树 dev/local 编译启动",
		"-m", "- 新增 scripts/dev.sh\n- Makefile 增加 dev 目标\n\nCo-authored-by: 某人 <x@y.z>")

	var big strings.Builder
	for i := 0; i < 3000; i++ {
		big.WriteString("line " + itoa(i) + " 中文 x\n")
	}
	write("big.txt", big.String())
	write("min.js", strings.Repeat("a=1;", 250000)+"\n")
	for i := 0; i < 300; i++ {
		write("many/f"+itoa(i)+".go", "package many\n// "+itoa(i)+"\n")
	}
	write("gbk.txt", "\xd6\xd0\xce\xc4 gbk\n")
	run("add", "-A")
	run("commit", "-q", "-m", artCrashLarge)

	run("merge", "-q", "--no-ff", "side", "-m", "Merge branch 'side'")
	return dir
}

// artCrashDetail is server-go's commitDetail (workspaces/git.go) over git.
func artCrashDetail(t *testing.T, dir, hash string) api.ArtGitCommitDetail {
	t.Helper()
	git := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return string(out)
	}
	f := strings.Split(git("log", "-1", "--format=%H%x00%h%x00%s%x00%b%x00%an%x00%ae%x00%aI%x00%P", hash), "\x00")
	args := []string{"diff-tree", "-p"}
	if strings.TrimSpace(f[7]) == "" {
		args = append(args, "--root")
	}
	var d api.ArtGitCommitDetail
	d.Hash, d.ShortHash, d.Message = strings.TrimSpace(f[0]), strings.TrimSpace(f[1]), strings.TrimSpace(f[2])
	d.Body, d.Author, d.AuthorEmail, d.Date = strings.TrimSpace(f[3]), strings.TrimSpace(f[4]), strings.TrimSpace(f[5]), strings.TrimSpace(f[6])
	d.Diff = git(append(args, hash)...)
	return d
}

// Clicking a commit in the Commit tab's history opens its detail without
// taking the app down, whatever the commit holds; a large commit opens
// in a bounded number of rows, its large files behind Load diff.
func TestArtCommitDetailNoCrash(t *testing.T) {
	dir := artCrashRepo(t)
	hashes := strings.Fields(func() string {
		out, _ := exec.Command("git", "-C", dir, "log", "--format=%H").Output()
		return string(out)
	}())
	var commits []api.ArtGitCommit
	details := map[string]api.ArtGitCommitDetail{}
	for _, h := range hashes {
		d := artCrashDetail(t, dir, h)
		details[h] = d
		commits = append(commits, d.ArtGitCommit)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case strings.HasSuffix(p, "/git/status"):
			b := "main"
			json.NewEncoder(w).Encode(api.ArtGitStatus{IsGitRepo: true, Branch: &b})
		case strings.HasSuffix(p, "/git/log"):
			json.NewEncoder(w).Encode(map[string]any{"commits": commits})
		case strings.Contains(p, "/git/commit/"):
			d, ok := details[p[strings.LastIndex(p, "/")+1:]]
			if !ok {
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(d)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, _ := liveApp()
	a.client = api.NewClient(srv.URL)
	tt := ui.NewTester(a.View, 1300, 800)
	frames := func(n int) {
		for i := 0; i < n; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	frames(3)
	s := a.artS()
	s.wsID, s.threadID = "w1", a.current
	a.artSetTab(artTabCommit)
	a.artSetOpen(true)
	wait := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out: %s", what)
			}
			time.Sleep(5 * time.Millisecond)
			frames(1)
		}
	}
	wait("history", func() bool { return len(s.gitp.commits) == len(commits) })
	for _, dark := range []bool{false, true} {
		tt.SetDark(dark)
		for _, cm := range commits {
			b, ok := tt.Find(cm.Message)
			if !ok {
				t.Fatalf("no row for %q: %v", cm.Message, tt.Texts())
			}
			// As a hand clicks: hovered (the row's tooltip up), pressed,
			// a pixel of drift, released, then a drag over the detail.
			x, y := b.X+b.W/2, b.Y+b.H/2
			tt.Move(x, y)
			frames(60)
			tt.Press(x, y)
			frames(2)
			tt.Move(x+3, y+1)
			tt.Release(x+3, y+1)
			wait("detail "+cm.Message, func() bool {
				return s.gitp.selCommit == cm.Hash && (s.gitp.detail != nil || s.gitp.detailErr)
			})
			if s.gitp.detailErr {
				t.Fatalf("detail failed for %q", cm.Message)
			}
			start := time.Now()
			frames(5)
			if per := time.Since(start) / 5; per > time.Second {
				t.Errorf("%q: a frame of its detail takes %v", cm.Message, per)
			}
			if !tt.HasText(cm.Message) {
				t.Fatalf("detail for %q not shown: %v", cm.Message, tt.Texts())
			}
			tt.Press(x, y+60)
			for i := 0; i < 6; i++ {
				tt.Move(x+float32(i*40), y+60+float32(i*30))
				frames(1)
			}
			tt.Release(x+240, y+240)
			// Each stat row scrolls to its file; the wheel goes through it all.
			for _, f := range artGParseDiff(s.gitp.detail.Diff) {
				s.gitp.detailJump = f.path
				frames(1)
			}
			for i := 0; i < 10; i++ {
				tt.Scroll(1100, 400, 0, 300)
				frames(1)
			}
			if cm.Message == artCrashLarge {
				artCrashLoadDiff(t, tt, s, frames)
			}
			s.gitp.selCommit, s.gitp.detailFor, s.gitp.detail = "", "", nil
			frames(3)
		}
	}
}

// artCrashLoadDiff checks the large commit's bounds: big.txt waits behind
// Load diff, the long line is cut, and Load diff shows the file.
func artCrashLoadDiff(t *testing.T, tt *ui.Tester, s *artState, frames func(int)) {
	t.Helper()
	const last = "line 2999 中文 x"
	// Only the files near the view are built, so each is scrolled to.
	s.gitp.detailJump = "min.js"
	frames(3)
	if tt.HasText(strings.Repeat("a=1;", artGLineMax)) {
		t.Fatalf("min.js's long line rendered whole")
	}
	s.gitp.detailJump = "big.txt"
	frames(3)
	if tt.HasText(last) {
		t.Fatalf("big.txt's 3000 lines rendered without Load diff")
	}
	if !tt.HasText("Large diffs are not rendered by default.") {
		t.Fatalf("no Large diff notice: %v", tt.Texts())
	}
	if err := tt.Click("Load diff"); err != nil {
		t.Fatalf("Load diff: %v", err)
	}
	frames(2)
	if !tt.HasText(last) {
		t.Fatalf("Load diff did not show big.txt")
	}
}

// A hunk whose lines all start "---" or "+++" (deleted SQL comments, an
// added "++i") is content, not a file header, and a chunk of no lines
// never shares a highlight with one of an empty line: that pair indexed
// a zero-length highlight and panicked.
func TestArtGDiffHunkDashesAndEmptyChunk(t *testing.T) {
	f := artGParseSingle("diff --git a/n.sql b/n.sql\n--- a/n.sql\n+++ b/n.sql\n@@ -1,2 +1,2 @@\n--- one\n+++i\n context")
	if f.add != 1 || f.del != 1 || len(f.chunks) != 1 || len(f.chunks[0].lines) != 3 {
		t.Fatalf("parsed %+v", f)
	}
	if got := f.chunks[0].lines[0]; got.kind != artGDel || got.text != "-- one" {
		t.Errorf("first line %+v", got)
	}
	if got := f.chunks[0].lines[1]; got.kind != artGAdd || got.text != "++i" {
		t.Errorf("second line %+v", got)
	}
	if hl := artGHighlight("x.go", false, nil); len(hl) != 0 {
		t.Fatalf("empty chunk: %d lines", len(hl))
	}
	if hl := artGHighlight("x.go", false, []artGLine{{artGCtx, ""}}); len(hl) != 1 {
		t.Fatalf("one empty line highlighted as %d lines", len(hl))
	}
	long := strings.Repeat("长", artGLineMax)
	if got := artGClipLine(long); len(got) > artGLineMax+len("…") || !strings.HasSuffix(got, "…") || !strings.HasPrefix(long, strings.TrimSuffix(got, "…")) {
		t.Errorf("clipped to %d bytes", len(got))
	}
}
