// Package ghstatus is the Go port of GET /api/github/status
// (getGitHubStatus in electron/server.ts, githubService.checkGitHubStatus):
// whether the GitHub CLI is installed and logged in, from `gh --version`
// and `gh auth status`.
//
// Go defers what it does not reproduce: on Windows a PATH entry libuv
// would join with the working directory (its search is winlook.go, G307),
// a gh on PATH that Go's lookup rejects (libuv would fail with EACCES, not
// ENOENT), spawn failures other than not-found, a gh killed by a signal,
// and output that is not valid UTF-8 or past Node's limits.
package ghstatus

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "github"

// Register adds the route.
func Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/github/status", Group, false, get)
}

// maxOut is GH_MAX_OUTPUT_BYTES; maxErr keeps stderr within the 256 chunks
// Node collects (a pipe chunk is at most 64 KiB).
const (
	maxOut = 8 * 1024 * 1024
	maxErr = 64 * 1024
)

var loggedIn = lazyre.New(`Logged in to [^ ]+ account ([^ ]+)`)

var errDefer = httpx.ErrDefer

type result struct {
	notFound bool   // spawn ENOENT
	ok       bool   // exit 0
	stdout   string // when ok
	errMsg   string // when !ok and !notFound: Node's rejection message
}

// lookGh is libuv's PATH search on Unix: the first PATH entry holding a
// file named gh. found=false is ENOENT; ok=false defers (an entry exists
// that Go's lookup would skip, so Node's error would not be ENOENT).
func lookGh() (path string, found, ok bool) {
	if os.Getenv("PATH") == "" {
		return "", false, false // libuv falls back to a default PATH
	}
	p, err := exec.LookPath("gh")
	if err == nil {
		return p, true, true
	}
	if !errors.Is(err, exec.ErrNotFound) {
		return "", false, false
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		if _, err := os.Stat(filepath.Join(dir, "gh")); err == nil {
			return "", false, false
		}
	}
	return "", false, true
}

// LookGh is lookGh for the workspace PR routes (internal/workspaces,
// B33), which spawn gh the way githubService.runGh does.
func LookGh() (path string, found, ok bool) { return lookGh() }

func run(r *http.Request, gh string, args ...string) (result, bool) {
	cmd := exec.CommandContext(r.Context(), gh, args...)
	hideWindow(cmd)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	if r.Context().Err() != nil || out.Len() > maxOut || errb.Len() > maxErr {
		return result{}, false
	}
	if err == nil {
		if !utf8.Valid(out.Bytes()) {
			return result{}, false
		}
		return result{ok: true, stdout: out.String()}, true
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() < 0 {
		return result{}, false // spawn failure or a signal: code null
	}
	if !utf8.Valid(errb.Bytes()) {
		return result{}, false
	}
	msg := errb.String()
	if msg == "" {
		msg = "gh command failed with code " + strconv.Itoa(ee.ExitCode())
	}
	return result{errMsg: msg}, true
}

func get(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	cwd, err := os.Getwd() // process.cwd(): Node inherits Go's
	if err != nil {
		return errDefer
	}
	gh, found, ok := LookGhIn(cwd)
	if !ok {
		return errDefer
	}
	out := jsonx.NewObject()
	if !found {
		out.Set("isInstalled", false)
		out.Set("isAuthenticated", false)
		out.Set("error", "GitHub CLI (gh) is not installed")
		httpx.JSON(w, r, 200, out)
		return nil
	}
	v, ok := run(r, gh, "--version")
	if !ok {
		return errDefer
	}
	if !v.ok {
		out.Set("isInstalled", false)
		out.Set("isAuthenticated", false)
		out.Set("error", v.errMsg)
		httpx.JSON(w, r, 200, out)
		return nil
	}
	a, ok := run(r, gh, "auth", "status")
	if !ok {
		return errDefer
	}
	out.Set("isInstalled", true)
	if !a.ok {
		out.Set("isAuthenticated", false)
		out.Set("error", `Not authenticated. Run "gh auth login" to authenticate.`)
	} else {
		out.Set("isAuthenticated", true)
		if m := loggedIn.FindStringSubmatch(a.stdout); m != nil {
			out.Set("username", m[1])
		}
	}
	httpx.JSON(w, r, 200, out)
	return nil
}
