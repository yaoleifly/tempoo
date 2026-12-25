package projecticon

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Files is ProjectFiles: where a folder's files are read, this machine's
// disk or another's through hc.
type Files interface {
	// Root is the checkout a folder is in, else the folder itself; false
	// for home or /.
	Root(cwd string) (string, bool)
	// Images are the image files under a root, relative and `/`-separated.
	Images(root string) ([]string, error)
	// Read is a file's bytes; nil when it can't be read or is too big.
	Read(root, rel string) []byte
}

// maxBytes is MAX_BYTES.
const maxBytes = 8 * 1024 * 1024

var imageGlobs = []string{"*.png", "*.svg", "*.ico", "*.jpg", "*.jpeg", "*.webp", "*.PNG", "*.SVG"}

// Local is localFiles: this machine's folders.
type Local struct {
	// Home is os.homedir().
	Home func() string
	// Env is the environment git runs in (nil: this process's).
	Env []string
}

// git runs git in a folder; false when it fails.
func (l Local) git(dir string, args ...string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	env := l.Env
	if env == nil {
		env = os.Environ()
	}
	cmd.Env = append(append([]string{}, env...), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	hideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	if cmd.Run() != nil || out.Len() > 64*1024*1024 {
		return "", false
	}
	return out.String(), true
}

func (l Local) Root(cwd string) (string, bool) {
	top, _ := l.git(cwd, "rev-parse", "--show-toplevel")
	top = strings.TrimSpace(top)
	if top == "" {
		top = cwd
	}
	root, err := filepath.Abs(top)
	if err != nil {
		return "", false
	}
	home := ""
	if l.Home != nil {
		if h, err := filepath.Abs(l.Home()); err == nil {
			home = h
		}
	}
	if tooWide(root, home) {
		return "", false
	}
	return root, true
}

// RootStands is whether the first .git from cwd up is root's: git answers
// with root then, as it did.
func (l Local) RootStands(cwd, root string) bool {
	for dir := filepath.Clean(cwd); ; {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir == root
		}
		up := filepath.Dir(dir)
		if up == dir {
			return false
		}
		dir = up
	}
}

// Stamp is the times of the checkout's index and top folder.
func (l Local) Stamp(root string) string {
	gitDir := filepath.Join(root, ".git")
	if b, err := os.ReadFile(gitDir); err == nil { // a worktree's
		g, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
		if !ok {
			return ""
		}
		if gitDir = filepath.FromSlash(g); !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(root, gitDir)
		}
	}
	index, err := os.Stat(filepath.Join(gitDir, "index"))
	if err != nil {
		return ""
	}
	top, err := os.Stat(root)
	if err != nil {
		return ""
	}
	return fmt.Sprint(index.ModTime().UnixNano(), " ", index.Size(), " ", top.ModTime().UnixNano())
}

func (l Local) Images(root string) ([]string, error) {
	if listed, ok := l.git(root, append([]string{"ls-files", "-z", "--cached", "--others", "--exclude-standard", "--"}, imageGlobs...)...); ok {
		var out []string
		for _, f := range strings.Split(listed, "\x00") {
			if f != "" {
				out = append(out, f)
			}
		}
		return out, nil
	}
	var out []string
	var walk func(dir, rel string, depth int)
	walk = func(dir, rel string, depth int) {
		if len(out) > 4000 || depth > 4 {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			r := e.Name()
			if rel != "" {
				r = rel + "/" + e.Name()
			}
			if e.IsDir() {
				if !skipDir.MatchString(strings.ToLower(e.Name())) && !strings.HasPrefix(e.Name(), ".") {
					walk(filepath.Join(dir, e.Name()), r, depth+1)
				}
			} else if e.Type().IsRegular() && imageRe.MatchString(e.Name()) {
				out = append(out, r)
			}
		}
	}
	walk(root, "", 0)
	return out, nil
}

func (l Local) Read(root, rel string) []byte {
	file := filepath.Join(root, rel)
	st, err := os.Stat(file)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > maxBytes {
		return nil
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	return b
}

// Exec is hc's machine.exec: a shell line run on a machine, its exit code
// and what it wrote.
type Exec func(machine, line string, timeoutS int) (code int, stdout []byte, err error)

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

var (
	rootLine = lazyre.New(`(?m)^R (.+)$`)
	homeLine = lazyre.New(`(?m)^H (.*)$`)
)

// Machine is machineFiles: another machine's folders, read through hc's
// machine.exec (a POSIX shell there).
type Machine struct {
	Exec    Exec
	Machine string
}

func (m Machine) Root(cwd string) (string, bool) {
	code, out, err := m.Exec(m.Machine, "cd "+shq(cwd)+` 2>/dev/null || exit 3; printf 'H %s\n' "$HOME"; t=$(git rev-parse --show-toplevel 2>/dev/null) || t=$(pwd -P); printf 'R %s\n' "$t"`, 15)
	if err != nil || code != 0 {
		return "", false
	}
	text := string(out)
	root, home := "", ""
	if r := rootLine.FindStringSubmatch(text); r != nil {
		root = strings.TrimSpace(r[1])
	}
	if h := homeLine.FindStringSubmatch(text); h != nil {
		home = strings.TrimSpace(h[1])
	}
	if root == "" || tooWide(root, home) {
		return "", false
	}
	return root, true
}

func (m Machine) Images(root string) ([]string, error) {
	globs := make([]string, len(imageGlobs))
	names := make([]string, len(imageGlobs))
	for i, g := range imageGlobs {
		globs[i] = shq(g)
		names[i] = "-name " + shq(g)
	}
	// git's list, else a shallow find that leaves out hidden folders and dependencies.
	line := "cd " + shq(root) + " 2>/dev/null || exit 3; " +
		"git ls-files -z --cached --others --exclude-standard -- " + strings.Join(globs, " ") + " 2>/dev/null || " +
		`find . -maxdepth 5 \( -name node_modules -o -name '.*' ! -name . \) -prune -o -type f \( ` + strings.Join(names, " -o ") + ` \) -print0 2>/dev/null | head -c 1048576`
	code, out, err := m.Exec(m.Machine, line, 20)
	if err != nil {
		return nil, err
	}
	if code != 0 && len(out) == 0 {
		return []string{}, nil
	}
	var files []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f = strings.TrimPrefix(f, "./"); f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

func (m Machine) Read(root, rel string) []byte {
	f := shq(strings.TrimRight(root, "/") + "/" + rel)
	code, out, err := m.Exec(m.Machine, fmt.Sprintf("[ -f %s ] && [ $(wc -c < %s) -le %d ] || exit 3; cat %s", f, f, maxBytes, f), 20)
	if err != nil || code != 0 || len(out) == 0 {
		return nil
	}
	return out
}
