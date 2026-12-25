package sidecar

import (
	"context"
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
		p, timedOut := fa6ShellPathCtx(ctx, 10*time.Second)
		if p == "" && timedOut {
			// A profile can be slow only while the machine boots, the
			// first shell warming the caches the second one reads: one
			// longer wait still yields its PATH (T3Code #35033).
			p, _ = fa6ShellPathCtx(ctx, 20*time.Second)
		}
		j.path, j.took = p, time.Since(start)
		close(j.done)
	}()
	return j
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
