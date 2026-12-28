package workspaces

// A folder resolve-path is asked for that is not on this computer may still
// be one Alma reaches (Discord: tovelo). A herdr pane working in WSL or on
// an SSH computer reports a POSIX folder (/home/u/proj) that a Windows host
// has no folder for. The remote workspace the user added for that computer
// is then the dock's workspace, so Files, Changes and Terminal go over ssh
// as they do in a chat; failing that, on Windows, the same path inside a WSL
// distro (\\wsl.localhost\<distro>\home\u\proj) is a local folder.
// Mirrors electron/workspaceResolvePath.ts.

import (
	"bytes"
	"os"
	"os/exec"
	"path"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

var (
	longUNCRe   = lazyre.New(`(?i)^\\\\\?\\UNC\\`)
	longDriveRe = lazyre.New(`^\\\\\?\\[A-Za-z]:`)
	wslUNCRe    = lazyre.New(`(?i)^[\\/]{2}(wsl\.localhost|wsl\$)[\\/]`)
	wslCutRe    = lazyre.New(`(?i)^[\\/](wsl\.localhost|wsl\$)[\\/]`)
)

// winLongPath drops Windows' extended-length prefix: a process's folder can
// be read back as \\?\UNC\wsl.localhost\… or \\?\C:\…, the same folder as
// \\wsl.localhost\… and C:\….
func winLongPath(p string) string {
	if longUNCRe.MatchString(p) {
		return `\\` + p[8:]
	}
	if longDriveRe.MatchString(p) {
		return p[4:]
	}
	return p
}

// wholeWslShare gives a WSL share that lost one of its two leading
// backslashes to a script's or JSON's escaping its own back: Windows takes
// \wsl.localhost\Ubuntu\… as a folder of the current drive,
// C:\wsl.localhost\… (alma-releases #1087: krin).
func wholeWslShare(p string) string {
	if !wslCutRe.MatchString(p) {
		return p
	}
	return `\\` + strings.ReplaceAll(p[1:], "/", `\`)
}

// posixFolder is raw as a POSIX folder ("/home/u/proj"), "" when it is not
// one (a drive or UNC path, or relative).
func posixFolder(raw string) string {
	p := strings.TrimSpace(raw)
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") {
		return ""
	}
	return path.Clean(p)
}

// remoteRowFor is the remote workspace a POSIX folder is in: the one at it,
// else the deepest one containing it; nil with none, or with two at one
// depth on different computers (which computer the pane is on can't be
// told). A live row wins over an archived one.
func remoteRowFor(dir string, rows []*workspace) *workspace {
	var best []*workspace
	depth := -1
	for _, r := range rows {
		if r.RemoteHostID() == "" {
			continue
		}
		root := posixFolder(r.Path())
		if root == "" {
			continue
		}
		inside := dir == root || (root == "/" && strings.HasPrefix(dir, "/")) || strings.HasPrefix(dir, root+"/")
		if !inside {
			continue
		}
		switch {
		case len(root) > depth:
			best, depth = []*workspace{r}, len(root)
		case len(root) == depth:
			best = append(best, r)
		}
	}
	var live []*workspace
	for _, r := range best {
		if r.ArchivedAt() == nil {
			live = append(live, r)
		}
	}
	if len(live) > 0 {
		best = live
	}
	if len(best) == 0 {
		return nil
	}
	for _, r := range best[1:] {
		if r.RemoteHostID() != best[0].RemoteHostID() {
			return nil
		}
	}
	return best[0]
}

// parseWslList reads `wsl.exe -l -v` (UTF-16LE, a header line, the default
// distro starred) into the distro names, the default's first.
func parseWslList(out []byte) []string {
	s := string(out)
	if bytes.IndexByte(out, 0) >= 0 {
		b := out
		if len(b) >= 2 && b[0] == 0xff && b[1] == 0xfe {
			b = b[2:]
		}
		u := make([]uint16, len(b)/2)
		for i := range u {
			u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
		}
		s = string(utf16.Decode(u))
	}
	var def, rest []string
	header := true
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r", ""), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if header {
			header = false
			continue
		}
		star := strings.HasPrefix(line, "*")
		f := strings.Fields(strings.TrimPrefix(line, "*"))
		if len(f) < 3 {
			continue
		}
		if star {
			def = append(def, f[0])
		} else {
			rest = append(rest, f[0])
		}
	}
	return append(def, rest...)
}

// wslUNCDirs is where a POSIX folder is in each distro, as Windows names it.
func wslUNCDirs(posix string, distros []string) []string {
	tail := strings.ReplaceAll(strings.TrimPrefix(posix, "/"), "/", `\`)
	var out []string
	for _, d := range distros {
		out = append(out, `\\wsl.localhost\`+d+`\`+tail, `\\wsl$\`+d+`\`+tail)
	}
	return out
}

var wslDistros struct {
	sync.Mutex
	at    time.Time
	names []string
}

// listWslDistros is this computer's WSL distros, read at most once a minute.
func listWslDistros() []string {
	wslDistros.Lock()
	defer wslDistros.Unlock()
	if time.Since(wslDistros.at) < time.Minute {
		return wslDistros.names
	}
	wslDistros.at = time.Now()
	wslDistros.names = nil
	cmd := exec.Command("wsl.exe", "-l", "-v")
	hideWindow(cmd)
	done := make(chan []byte, 1)
	go func() {
		out, _ := cmd.Output()
		done <- out
	}()
	select {
	case out := <-done:
		wslDistros.names = parseWslList(out)
	case <-time.After(5 * time.Second):
		if cmd.Process != nil {
			cmd.Process.Kill() //nolint:errcheck
		}
	}
	return wslDistros.names
}

// WslFolderHere is, on Windows, a folder inside WSL as Windows names it: a
// pane working in WSL, or another computer handing a chat over to one, names
// its folder the Linux way (/home/u/app), which is no folder on Windows. The
// first distro that has it, the default first: \\wsl.localhost\<distro>\home\u\app.
// "" elsewhere, for a path that is not a Linux one, or one no distro has
// (electron/herdr/files.ts wslFolderHere; Discord: -。-).
func WslFolderHere(posix string) string {
	if runtime.GOOS != "windows" {
		return ""
	}
	return wslHostFolder(posix, listWslDistros(), func(p string) bool {
		st, err := os.Stat(p)
		return err == nil && st.IsDir()
	})
}

// wslHostFolder is WslFolderHere over the given distros (files.ts wslHostFolder).
func wslHostFolder(posix string, distros []string, isDir func(string) bool) string {
	if !strings.HasPrefix(posix, "/") || strings.HasPrefix(posix, "//") || strings.HasPrefix(posix, `/\`) {
		return ""
	}
	tail := posix
	if len(tail) > 1 {
		tail = strings.TrimRight(tail, "/")
	}
	for _, d := range wslUNCDirs(tail, distros) {
		if isDir(d) {
			return d
		}
	}
	return ""
}

// WslRoots is the top of each of this computer's WSL distros as Windows
// names it (\\wsl.localhost\Ubuntu\), the default's first, for a folder
// picker's list of drives; nil elsewhere, and while wsl.exe takes longer than
// wait to say (the answer is kept for the next time). The distros are not
// touched, so one that is stopped stays so until it is opened.
func WslRoots(wait time.Duration) []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	ch := make(chan []string, 1)
	go func() { ch <- listWslDistros() }()
	select {
	case names := <-ch:
		return wslRoots(names)
	case <-time.After(wait):
		return nil
	}
}

// wslRoots is WslRoots of the given distros: Docker Desktop's own hold
// nobody's folders.
func wslRoots(distros []string) []string {
	var out []string
	for _, d := range distros {
		if !strings.HasPrefix(strings.ToLower(d), "docker-desktop") {
			out = append(out, `\\wsl.localhost\`+d+`\`)
		}
	}
	return out
}

// isWslUNC reports whether p is a folder inside a WSL distro.
func isWslUNC(p string) bool { return wslUNCRe.MatchString(p) }

// wslGitEnv is the environment a git command in a WSL folder adds: Git for
// Windows sees the distro's files owned by someone else and refuses the
// repository ("dubious ownership") until it is a safe.directory. Given on
// the command's own config (GIT_CONFIG_*), which git honours for it, so
// the user's config is left as it is.
func wslGitEnv(cwd string, env []string) []string {
	if !isWslUNC(cwd) {
		return env
	}
	n := 0
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "GIT_CONFIG_COUNT="); ok {
			n, _ = strconv.Atoi(v)
		}
	}
	i := strconv.Itoa(n)
	return append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(n+1), "GIT_CONFIG_KEY_"+i+"=safe.directory", "GIT_CONFIG_VALUE_"+i+"=*")
}

// statDirWithin is whether p is a folder, waiting at most d: a distro that
// has to start may take a while, and resolve-path must not hang on it.
func statDirWithin(p string, d time.Duration) bool {
	done := make(chan bool, 1)
	go func() {
		fi, err := os.Stat(p)
		done <- err == nil && fi.IsDir()
	}()
	select {
	case ok := <-done:
		return ok
	case <-time.After(d):
		return false
	}
}
