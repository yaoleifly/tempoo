package sidecar

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// Origin runs fix-path in its main process before the server starts
// (main.ts ensurePathFixed): an app started from Finder, the Dock or a
// desktop entry gets launchd's or the session's minimal PATH, without
// Homebrew, nvm, ~/.local/bin and the like, and the server, MCP servers,
// ACP agents and Bash tools inherit it. fa6FixPath does the same once per
// process, before the first server starts: PATH becomes the login shell's
// ($SHELL -ilc), followed by the entries only this process had.

var fa6PathOnce sync.Once

// fa6TimedOut is whether the last fa6ShellPath ran out of time.
var fa6TimedOut atomic.Bool

const fa6EnvMark = "_ALMA_SHELL_ENV_"

var fa6ANSI = lazyre.New("\x1b\\[[0-9;?]*[ -/]*[@-~]")

// fa6FixPath merges the login shell's PATH into the process's (darwin and
// linux; ALMA_FA6_NO_FIXPATH=1 skips it).
func fa6FixPath() {
	if runtime.GOOS == "windows" || os.Getenv("ALMA_FA6_NO_FIXPATH") == "1" {
		return
	}
	fa6PathOnce.Do(func() {
		j := fa6TakePathJob()
		if j == nil {
			j = fa6StartPathJob()
		}
		<-j.done
		shellPath := j.path
		before := os.Getenv("PATH")
		merged := fa6MergePath(shellPath, before)
		if runtime.GOOS == "darwin" && shellPath == "" {
			// fix-path's fallback when the shell gives nothing.
			merged = fa6MergePath("/opt/homebrew/bin:/usr/local/bin", before)
		}
		if merged != before {
			os.Setenv("PATH", merged)
			log.Printf("PATH from the login shell in %v: %s", j.took.Round(time.Millisecond), merged)
		}
	})
}

// The login shell is the slowest step before the server can start (HQ's
// native.log: 552ms to 1.43s), and it waited for the window to be built
// and the keychain to answer. PrewarmPath starts it as the launch begins,
// alongside them; fa6FixPath then takes its answer, and only then is PATH
// changed, as before. A launch that attaches to a running server drops the
// lookup (fa6DropPathJob) and its shell is stopped.
type fa6PathJob struct {
	done   chan struct{} // closed once path and took are set
	path   string
	took   time.Duration
	cancel context.CancelFunc
}

var (
	fa6JobMu sync.Mutex
	fa6Job   *fa6PathJob // started by PrewarmPath, not yet taken
)

// PrewarmPath starts looking up the login shell's PATH for the server the
// launch is about to start (darwin and linux; ALMA_FA6_NO_FIXPATH=1 skips
// it).
func PrewarmPath() {
	if runtime.GOOS == "windows" || os.Getenv("ALMA_FA6_NO_FIXPATH") == "1" {
		return
	}
	fa6JobMu.Lock()
	defer fa6JobMu.Unlock()
	if fa6Job == nil {
		fa6Job = fa6StartPathJob()
	}
}

func fa6StartPathJob() *fa6PathJob {
	ctx, cancel := context.WithCancel(context.Background())
	j := &fa6PathJob{done: make(chan struct{}), cancel: cancel}
	go func() {
		defer cancel()
		start := time.Now()
		if cached, ok := fa6LoadCachedPath(); ok {
			j.path, j.took = cached, time.Since(start)
			close(j.done)
			return
		}
		p, timedOut := fa6ShellPathCtx(ctx, 10*time.Second)
		if p == "" && timedOut {
			// A profile can be slow only while the machine boots, the
			// first shell warming the caches the second one reads: one
			// longer wait still yields its PATH (T3Code #35033).
			p, _ = fa6ShellPathCtx(ctx, 20*time.Second)
		}
		if p != "" {
			fa6SaveCachedPath(p)
		}
		j.path, j.took = p, time.Since(start)
		close(j.done)
	}()
	return j
}

type fa6PathFileStamp struct {
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"`
}

type fa6PathCacheEntry struct {
	Shell  string             `json:"shell"`
	Stamps []fa6PathFileStamp `json:"stamps"`
	Path   string             `json:"path"`
}

func fa6ShellBin() string {
	sh := os.Getenv("SHELL")
	if sh == "" {
		sh = "/bin/sh"
		if runtime.GOOS == "darwin" {
			sh = "/bin/zsh"
		}
	}
	return sh
}

func fa6ProfileFiles(home string) []string {
	files := []string{"/etc/paths", "/etc/profile", "/etc/zprofile", "/etc/zshrc"}
	if home != "" {
		files = append(files,
			filepath.Join(home, ".zshenv"),
			filepath.Join(home, ".zprofile"),
			filepath.Join(home, ".zshrc"),
			filepath.Join(home, ".zlogin"),
			filepath.Join(home, ".bash_profile"),
			filepath.Join(home, ".bashrc"),
			filepath.Join(home, ".profile"),
		)
	}
	return files
}

func fa6CollectStamps(home string) []fa6PathFileStamp {
	files := fa6ProfileFiles(home)
	out := make([]fa6PathFileStamp, 0, len(files))
	for _, f := range files {
		fi, err := os.Stat(f)
		if err != nil {
			continue
		}
		out = append(out, fa6PathFileStamp{
			Path:  f,
			Size:  fi.Size(),
			Mtime: fi.ModTime().UnixNano(),
		})
	}
	return out
}

func fa6StampsEqual(a, b []fa6PathFileStamp) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func fa6PathCacheFile() string {
	dir := DataDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "shell-path-cache.json")
}

func fa6LoadCachedPath() (string, bool) {
	if os.Getenv("ALMA_FA6_NO_PATH_CACHE") == "1" {
		return "", false
	}
	p := fa6PathCacheFile()
	if p == "" {
		return "", false
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return "", false
	}
	var e fa6PathCacheEntry
	if json.Unmarshal(raw, &e) != nil || e.Path == "" {
		return "", false
	}
	if e.Shell != fa6ShellBin() {
		return "", false
	}
	home, _ := os.UserHomeDir()
	if !fa6StampsEqual(e.Stamps, fa6CollectStamps(home)) {
		return "", false
	}
	return e.Path, true
}

func fa6SaveCachedPath(path string) {
	if os.Getenv("ALMA_FA6_NO_PATH_CACHE") == "1" || path == "" {
		return
	}
	p := fa6PathCacheFile()
	if p == "" {
		return
	}
	home, _ := os.UserHomeDir()
	b, err := json.Marshal(fa6PathCacheEntry{
		Shell:  fa6ShellBin(),
		Stamps: fa6CollectStamps(home),
		Path:   path,
	})
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	tmp := p + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, p)
	}
}

func fa6TakePathJob() *fa6PathJob {
	fa6JobMu.Lock()
	defer fa6JobMu.Unlock()
	j := fa6Job
	fa6Job = nil
	return j
}

// fa6DropPathJob stops a prewarmed lookup nobody will take.
func fa6DropPathJob() {
	if j := fa6TakePathJob(); j != nil {
		j.cancel()
	}
}

// fa6ShellPath is PATH in the environment of an interactive login shell,
// or "".
func fa6ShellPath(timeout time.Duration) string {
	p, timedOut := fa6ShellPathCtx(context.Background(), timeout)
	fa6TimedOut.Store(timedOut)
	return p
}

// fa6ShellPathCtx is fa6ShellPath under parent, saying whether it ran out
// of time.
func fa6ShellPathCtx(parent context.Context, timeout time.Duration) (path string, timedOut bool) {
	sh := os.Getenv("SHELL")
	if sh == "" {
		sh = "/bin/sh"
		if runtime.GOOS == "darwin" {
			sh = "/bin/zsh"
		}
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, sh, "-ilc", "printf '%s' '"+fa6EnvMark+"'; env; printf '%s' '"+fa6EnvMark+"'; exit")
	// As shell-env: oh-my-zsh must not ask to update.
	cmd.Env = append(os.Environ(), "DISABLE_AUTO_UPDATE=true", "ZSH_TMUX_AUTOSTARTED=true", "ZSH_TMUX_AUTOSTART=false")
	cmd.WaitDelay = time.Second // a shell that leaves a child holding stdout
	fa6NoTerminal(cmd)
	out, err := cmd.Output()
	timedOut = ctx.Err() == context.DeadlineExceeded && parent.Err() == nil
	if err != nil && len(out) == 0 {
		if parent.Err() == nil {
			log.Printf("login shell %s: %v", sh, err)
		}
		return "", timedOut
	}
	return fa6ParseShellPath(string(out)), timedOut
}

// fa6ParseShellPath finds PATH between the marks of fa6ShellPath's output.
func fa6ParseShellPath(out string) string {
	parts := strings.Split(out, fa6EnvMark)
	if len(parts) < 3 {
		return ""
	}
	for _, line := range strings.Split(fa6ANSI.ReplaceAllString(parts[1], ""), "\n") {
		if v, ok := strings.CutPrefix(line, "PATH="); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// fa6MergePath is first's entries, then those of second it lacks.
func fa6MergePath(first, second string) string {
	seen := map[string]bool{}
	var out []string
	for _, list := range []string{first, second} {
		for _, d := range filepath.SplitList(list) {
			if d == "" || seen[d] {
				continue
			}
			seen[d] = true
			out = append(out, d)
		}
	}
	return strings.Join(out, string(os.PathListSeparator))
}
