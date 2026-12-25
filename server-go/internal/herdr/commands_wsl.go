package herdr

import (
	"context"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Windows: the "/" and "$" lists of an agent running inside WSL. Its pane
// reports the Linux folder (/home/u/app), and its own commands and skills
// are in the distro's home, not the Windows one (commands.ts
// wslCommandRoots; Discord: -。-).

var (
	wslShareRe = lazyre.New(`(?i)^([\\/]{2}(?:wsl\.localhost|wsl\$)[\\/][^\\/]+)`)
	wslHomeRe  = lazyre.New(`^/(root|home/[^/]+)(?:/|$)`)
)

// linuxAbs: a path starting with one / (not // or /\).
func linuxAbs(p string) bool {
	return strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && !strings.HasPrefix(p, `/\`)
}

// wslRoots is wslCommandRoots: the distro's home and the pane's folder as
// Windows names them; ok=false for a pane not in WSL. toHost is
// wslFolderHere ("" for none), guestHome asks a distro for its user's home
// when the folder is not under one ("" for none).
func wslRoots(cwd string, toHost, guestHome func(string) string) (home, host string, ok bool) {
	if cwd == "" {
		return "", "", false
	}
	host = cwd
	if linuxAbs(cwd) {
		host = toHost(cwd)
	}
	if host == "" {
		return "", "", false
	}
	distro, posix, isGuest := wslGuestFolder(host)
	if !isGuest {
		return "", "", false
	}
	m := wslShareRe.FindStringSubmatch(host)
	if m == nil {
		return "", "", false
	}
	if hm := wslHomeRe.FindString(posix); hm != "" {
		home = strings.TrimSuffix(hm, "/")
	} else {
		home = guestHome(distro)
	}
	if !strings.HasPrefix(home, "/") {
		return "", "", false
	}
	return m[1] + strings.ReplaceAll(home, "/", `\`), host, true
}

var wslHomes = struct {
	sync.Mutex
	of map[string]string
}{of: map[string]string{}}

// wslHomeExec runs wsl.exe (a variable for tests, which never run the real one).
var wslHomeExec = func(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "wsl.exe", args...)
	worktreeProcAttr(cmd)
	return cmd.Output()
}

// wslHomeOf is index.ts wslHomeOf: a distro's user's home, asked once;
// "" when it won't say.
func wslHomeOf(distro string) string {
	wslHomes.Lock()
	defer wslHomes.Unlock()
	if h, seen := wslHomes.of[distro]; seen {
		return h
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	home := ""
	if out, err := wslHomeExec(ctx, "-d", distro, "-e", "sh", "-c", `printf %s "$HOME"`); err == nil {
		if h := jsonx.TrimJS(string(out)); strings.HasPrefix(h, "/") {
			home = h
		}
	}
	wslHomes.of[distro] = home
	return home
}
