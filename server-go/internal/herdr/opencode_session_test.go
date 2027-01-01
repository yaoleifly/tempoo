package herdr

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/store"
)

// A terminal shows a session of another folder too (`opencode -s`, /open, the
// session list): its title names it (X: @elespitter). opencode-session.test.ts
// has the same cases.
func TestOpencodeSessionOfAnotherFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	home := t.TempDir()
	dir := herdrtranscript.OpencodeDataDir("", home)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(herdrtranscript.OpencodeDb(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	write := func(sql string) {
		t.Helper()
		if _, err := db.Exec(sql); err != nil {
			t.Fatal(err)
		}
	}
	write(`CREATE TABLE session_v2 (id text PRIMARY KEY, parent_id text, directory text NOT NULL, title text, time_updated integer NOT NULL, time_archived integer);
		INSERT INTO session_v2 VALUES
		('ses_here', NULL, '/w', 'Fix the header', 900, NULL),
		('ses_away', NULL, '/w2', 'Greeting', 100, NULL),
		('ses_awaychild', 'ses_away', '/w2', 'Greeting', 950, NULL),
		('ses_gone', NULL, '/w3', 'Greeting', 950, 960),
		('ses_long', NULL, '/w2', 'Écris a very long title that OpenCode cuts', 120, NULL),
		('ses_old', NULL, '/w2', 'Tidy up', 100, NULL),
		('ses_new', NULL, '/w3', 'Tidy up', 700, NULL),
		('ses_twin1', NULL, '/w2', 'Twins', 100, NULL),
		('ses_twin2', NULL, '/w3', 'Twins', 110, NULL)`)
	var panes []any
	s := NewPaneSources(PaneSourcesOptions{
		Home:        home,
		Getenv:      func(string) string { return "" },
		RawSnapshot: func() *jsonx.Object { return obj("panes", panes) },
	})
	pane := func(id, cwd, title string) any {
		return obj("pane_id", id, "agent", "opencode", "cwd", cwd, "terminal_title_stripped", title)
	}
	look := func(title, want string) {
		t.Helper()
		panes = []any{pane("p1", "/w", title)}
		if got := s.resolveOpencodeSession("p1", "/w", title, 500); got != want {
			t.Fatalf("%q: %q, want %q", title, got, want)
		}
	}
	look("OpenCode", "ses_here")
	look("OC | Greeting", "ses_away")
	look("OC | Greeting", "ses_away")
	look("OC | Écris a very long title…", "ses_long")
	look("OC | Tidy up", "ses_new") // the one worked on since the tab opened
	look("OC | Twins", "")          // no telling which: not another chat
	look("OC | Fix the header", "ses_here")

	// Its own folder's first, and a session another tab shows isn't taken.
	write(`INSERT INTO session_v2 VALUES ('ses_mine', NULL, '/w', 'Greeting', 50, NULL)`)
	look("OC | Greeting", "ses_mine")
	panes = []any{pane("p1", "/w", "OC | Greeting"), pane("p2", "/w5", "OC | Greeting")}
	if got := s.resolveOpencodeSession("p2", "/w5", "OC | Greeting", 500); got != "ses_away" {
		t.Fatalf("another tab: %q", got)
	}

	// In a folder with nothing of its own, the chat stays when the title goes
	// back to OpenCode's name, as a session of the folder does.
	panes = []any{pane("p2", "/w5", "OpenCode")}
	if got := s.resolveOpencodeSession("p2", "/w5", "OpenCode", 500); got != "ses_away" {
		t.Fatalf("title gone: %q", got)
	}
}

// The terminal's own opencode answers for the terminal's sessions, not
// another version earlier on the server's PATH (X: @elespitter).
func TestOpencodeRunsTheTerminalsOwn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts stand in for OpenCode")
	}
	t.Setenv("HOME", t.TempDir())
	one, two := t.TempDir(), t.TempDir()
	for dir, says := range map[string]string{one: "1", two: "2"} {
		if err := os.WriteFile(filepath.Join(dir, "opencode"), []byte("#!/bin/sh\necho "+says+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	sep := string(os.PathListSeparator)
	t.Setenv("PATH", one+sep+os.Getenv("PATH"))
	was := agentLoginEnv.Load()
	defer agentLoginEnv.Store(was)
	run := func(want string) {
		t.Helper()
		if out, err := runAgentCommand("", "opencode", "models"); err != nil || strings.TrimSpace(out) != want {
			t.Fatalf("ran %q %v, want %s", out, err, want)
		}
	}
	agentLoginEnv.Store(nil)
	run("1")
	SetAgentLoginEnv(func(context.Context) []string { return []string{"PATH=" + two + sep + one + sep + "/usr/bin"} })
	run("2")
	// A shell without one, or that says nothing, leaves the server's.
	SetAgentLoginEnv(func(context.Context) []string { return []string{"PATH=/usr/bin"} })
	run("1")
	SetAgentLoginEnv(func(context.Context) []string { return nil })
	run("1")
}

// An AppImage's own variables stay out of the core's terminals.
func TestCoreEnvAppImage(t *testing.T) {
	env := []string{"APPIMAGE=/a/Alma.AppImage", "APPDIR=/tmp/.mount_Alma", "ARGV0=./Alma.AppImage", "OWD=/a", "PATH=/usr/bin", "HOME=/h"}
	if got := strings.Join(CoreEnv(env, "linux", "/x/alma-server"), " "); got != "PATH=/usr/bin HOME=/h" {
		t.Errorf("env = %s", got)
	}
	if len(env) != 6 || env[0] != "APPIMAGE=/a/Alma.AppImage" {
		t.Error("the input changed")
	}
	plain := []string{"ARGV0=mine", "PATH=/usr/bin"}
	if got := CoreEnv(plain, "linux", "/x/alma-server"); len(got) != 2 {
		t.Errorf("not an AppImage: %q", got)
	}
}

// Core started without XDG_RUNTIME_DIR listens in systemd's folder.
func TestCoreSocketInTheUserRuntimeDir(t *testing.T) {
	was := userRuntimeDir
	defer func() { userRuntimeDir = was }()
	userRuntimeDir = func() string { return "/run/user/7" }
	none := func(string) string { return "" }
	first := func(env func(string) string, goos string) string {
		return filepath.ToSlash(coreSocketCandidates(env, "/h", goos)[0])
	}
	if got := first(none, "linux"); got != "/run/user/7/herdr-core/default/default.sock" {
		t.Error(got)
	}
	if got := first(none, "darwin"); got != "/h/.local/state/herdr-core/default/default.sock" {
		t.Error(got)
	}
	if got := first(func(k string) string {
		if k == "XDG_RUNTIME_DIR" {
			return "/r"
		}
		return ""
	}, "linux"); got != "/r/herdr-core/default/default.sock" {
		t.Error(got)
	}
}

// A shell that is asked something can't stop the server: it runs in a
// session of its own.
func TestProbeRunsInItsOwnSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no sessions")
	}
	out := strings.Fields(runProbe(context.Background(), "/bin/sh", []string{"-c", "echo $$; ps -o pgid= -p $$"}, t.TempDir(), os.Environ()))
	if len(out) != 2 || out[0] != out[1] {
		t.Fatalf("pid and process group: %q", out)
	}
}
