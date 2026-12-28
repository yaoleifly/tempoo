package herdr

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
	"time"
	"unicode"
)

// What a command says past its cap stops it: os/exec must come through
// cappedBuf's Write (postmortem 750).
func TestExecRunCap(t *testing.T) {
	switch os.Getenv("EXEC_RUN_SAYS") {
	case "much":
		for range 64 { // 64 MB
			if _, err := os.Stdout.WriteString(strings.Repeat("x", 1<<20)); err != nil {
				break
			}
		}
		time.Sleep(20 * time.Second)
		os.Exit(0)
	case "just enough":
		os.Stdout.WriteString(strings.Repeat("x", prMaxBuffer))
		os.Exit(0)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-test.run=^TestExecRunCap$"}
	t.Setenv("EXEC_RUN_SAYS", "much")
	at := time.Now()
	out, err := execRun(context.Background(), self, args, t.TempDir())
	if err == nil || err.Error() != "stdout maxBuffer length exceeded" || out != "" {
		t.Fatalf("%d bytes, %v", len(out), err)
	}
	if took := time.Since(at); took > 10*time.Second {
		t.Errorf("stopped after %v", took)
	}
	t.Setenv("EXEC_RUN_SAYS", "just enough")
	if out, err = execRun(context.Background(), self, args, t.TempDir()); err != nil || len(out) != prMaxBuffer {
		t.Fatalf("%d bytes, %v", len(out), err)
	}
}

func TestScanLines(t *testing.T) {
	long := strings.Repeat("l", 200_000)
	for _, text := range []string{"", "\n", "a", "a\n", "a\n\nb", "\r\n", long, long + "\n" + long + "\nz\n", "a\n" + long} {
		want := strings.Split(text, "\n")
		if want[len(want)-1] == "" {
			want = want[:len(want)-1]
		}
		var got []string
		if stopped, err := scanLines(iotest.HalfReader(strings.NewReader(text)), func(l []byte) bool {
			got = append(got, string(l))
			return true
		}); stopped || err != nil {
			t.Fatal(stopped, err)
		}
		if len(got)+len(want) > 0 && !reflect.DeepEqual(got, want) {
			t.Fatalf("%.20q: %d lines, want %d", text, len(got), len(want))
		}
		n := 0
		if stopped, _ := scanLines(strings.NewReader(text), func([]byte) bool { n++; return false }); stopped != (len(want) > 0) || n > 1 {
			t.Fatalf("%.20q: stopped %v after %d", text, stopped, n)
		}
	}
	if _, err := scanLines(iotest.ErrReader(errors.New("gone")), nil); err == nil {
		t.Fatal("no error")
	}
}

func TestLandedGitLines(t *testing.T) {
	_, _, clone := landedRepos(t)
	n := 0
	if err := landedGitLines(context.Background(), []string{"log", "--format=%H"}, clone, func(l []byte) bool {
		n += len(l)
		return true
	}); err != nil || n != 40 {
		t.Fatal(n, err)
	}
	if err := landedGitLines(context.Background(), []string{"log", "--no-such-option"}, clone, func([]byte) bool { return true }); err == nil {
		t.Fatal("a failed git gave no error")
	}
	if err := landedGitLines(context.Background(), []string{"log"}, clone, func([]byte) bool { return false }); err != nil {
		t.Fatal(err)
	}
}

// wholeLineSet is how a patch was read until postmortem 750: whole, and split.
func wholeLineSet(patch string) map[diffLine]bool {
	out := map[diffLine]bool{}
	path, minus := "", ""
	header := false
	for _, l := range strings.Split(patch, "\n") {
		switch {
		case strings.HasPrefix(l, "diff --git "):
			header, path, minus = true, "", ""
			continue
		case header && strings.HasPrefix(l, "--- "):
			minus = diffPath(l[4:], "a/")
			continue
		case header && strings.HasPrefix(l, "+++ "):
			path = diffPath(l[4:], "b/")
			if path == "" {
				path = minus
			}
			continue
		case strings.HasPrefix(l, "@@"):
			header = false
			continue
		}
		if header || path == "" || l == "" || (l[0] != '+' && l[0] != '-') {
			continue
		}
		text := strings.TrimSpace(l[1:])
		n := 0
		for _, r := range text {
			if !unicode.IsSpace(r) {
				n++
			}
		}
		if n >= 4 {
			out[diffLine{path, l[0], text}] = true
		}
	}
	return out
}

// wholeLandsByContent is landsByContent as it was, over git's whole answers.
func wholeLandsByContent(ctx context.Context, run gitRun, cwd, base, head, mb string) bool {
	diff := []string{"--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "-U0"}
	out, err := run(ctx, append(append([]string{"diff"}, diff...), mb, head), cwd)
	if err != nil {
		return false
	}
	ours := wholeLineSet(out)
	if len(ours) == 0 {
		return false
	}
	if out, err = run(ctx, append(append([]string{"diff"}, diff...), base, head), cwd); err != nil {
		return false
	}
	missing, paths := map[diffLine]bool{}, map[string]bool{}
	for k := range wholeLineSet(out) {
		if ours[k] {
			missing[k], paths[k.path] = true, true
		}
	}
	if len(missing) == 0 {
		return true
	}
	if len(paths) > 200 {
		return false
	}
	args := append(append([]string{"log"}, diff...), "-p", "--format=", mb+".."+base, "--")
	for p := range paths {
		args = append(args, ":(literal)"+p)
	}
	if out, err = run(ctx, args, cwd); err != nil {
		return false
	}
	was := wholeLineSet(out)
	left := 0
	for k := range missing {
		if !was[k] {
			left++
		}
	}
	return left == 0 || (left <= 3 && left*1000 <= len(ours))
}

// Read line by line, asked for the branch's own files and stopped early, the
// answer is the one the whole patches gave: odd names, bytes that aren't
// UTF-8, deleted files, CRLF, files git calls binary.
func TestLandsByContentAsWhole(t *testing.T) {
	r := rand.New(rand.NewSource(749))
	root := t.TempDir()
	names := []string{"a.txt", "sp ace.txt", "日本.txt", "tab\tname.txt", "q\"uote.txt", "[x]*.txt", "d/deep.txt", "gone.txt", "b.bin"}
	texts := []string{"alpha one", "  beta two ", "gamma\r", "日本語です", "caf\xe9 latin", "ab", "@@ not a header", "--- a/x", "+++ b/x", "diff --git a/x b/x", "\u3000wide\u3000", "long " + strings.Repeat("z", 70_000)}
	ctx := context.Background()
	yes := 0
	for round := range 24 {
		dir := filepath.Join(root, fmt.Sprint(round))
		landedGitT(t, root, "init", "-q", "-b", "main", dir)
		put := func(k int) {
			for range k {
				p := filepath.Join(dir, names[r.Intn(len(names))])
				os.MkdirAll(filepath.Dir(p), 0o755)
				was, _ := os.ReadFile(p)
				lines := strings.SplitAfter(string(was), "\n")
				at := r.Intn(len(lines) + 1)
				add := fmt.Sprintf("%s %d\n", texts[r.Intn(len(texts))], r.Intn(40))
				if strings.HasSuffix(p, ".bin") {
					add = "\x00\x01" + add
				}
				if r.Intn(9) == 0 {
					os.Remove(p)
					continue
				}
				if err := os.WriteFile(p, []byte(strings.Join(lines[:at], "")+add+strings.Join(lines[at:], "")), 0o644); err != nil {
					t.Skip(err) // Windows has no such names
				}
			}
			landedGitT(t, dir, "add", "-A")
			landedGitT(t, dir, "commit", "-q", "--allow-empty", "-m", "x")
		}
		put(20)
		mb := revT(t, dir)
		landedGitT(t, dir, "checkout", "-q", "-b", "work")
		put(1 + r.Intn(6))
		put(r.Intn(3))
		head := revT(t, dir)
		landedGitT(t, dir, "checkout", "-q", "main")
		put(r.Intn(8))
		if round%3 != 0 { // main takes the work, and goes on
			exec.Command("git", "-C", dir, "checkout", "work", "--", ".").Run()
			landedGitT(t, dir, "add", "-A")
			landedGitT(t, dir, "commit", "-q", "--allow-empty", "-m", "squash")
			put(r.Intn(8))
		}
		base := revT(t, dir)
		want := wholeLandsByContent(ctx, landedGit, dir, base, head, mb)
		if got := landsByContent(ctx, landedGitLines, dir, base, head, mb); got != want {
			t.Errorf("round %d: %v, want %v", round, got, want)
		}
		sub := filepath.Join(dir, "sub")
		os.MkdirAll(sub, 0o755)
		if got := landsByContent(ctx, landedGitLines, sub, base, head, mb); got != want {
			t.Errorf("round %d in a folder of the repository: %v, want %v", round, got, want)
		}
		if want {
			yes++
		}
	}
	if yes < 4 || yes > 20 {
		t.Errorf("%d of 24 landed: the rounds don't tell the two apart", yes)
	}
}

func revT(t *testing.T, dir string) string {
	t.Helper()
	out, err := landedGit(context.Background(), []string{"rev-parse", "HEAD"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func TestLiteralPaths(t *testing.T) {
	files := map[string]bool{"a [b].txt": true}
	if got := literalPaths(files); len(got) != 1 || got[0] != ":(top,literal)a [b].txt" {
		t.Fatal(got)
	}
	for i := range 150 {
		files[strings.Repeat("d", 200)+fmt.Sprint(i)] = true
	}
	if literalPaths(files) != nil {
		t.Fatal("more than a Windows command takes")
	}
}
