package acproutes

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// codexScript puts a codex that runs body on a PATH of its own.
func codexScript(t *testing.T, body string) (*Service, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a shell script")
	}
	bin, home := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	path := bin + ":/usr/bin:/bin"
	return &Service{Host: acpsession.Host{
		GOOS: runtime.GOOS, Home: t.TempDir(),
		Getenv: func(k string) string {
			if k == "PATH" {
				return path
			}
			return ""
		},
		Environ: func() []string { return []string{"PATH=" + path, "CODEX_HOME=/elsewhere"} },
	}}, home
}

// The answers are codex-cli 0.180.0's own.
const (
	codexHello  = `{"id":1,"result":{"userAgent":"alma/0.180.0","codexHome":"/h","platformFamily":"unix","platformOs":"macos"}}`
	codexNotice = `{"method":"remoteControl/status/changed","params":{"status":"disabled","environmentId":null},"emittedAtMs":1798268432526}`
	codexLimits = `{"id":2,"result":{"ordinaryUsageAllowed":true,"rateLimits":{"limitId":"codex","limitName":null,"primary":{"usedPercent":3,"windowDurationMins":300,"resetsAt":1798277432},"secondary":{"usedPercent":1,"windowDurationMins":10080,"resetsAt":1798872432},"credits":{"hasCredits":false,"unlimited":false,"balance":"0"},"planType":"pro"}}}`
)

func TestReadCodexLimits(t *testing.T) {
	s, home := codexScript(t, `
[ "$1" = app-server ] || exit 9
read a; echo "$a" >> "$CODEX_HOME/asked"
echo '`+codexHello+`'
echo '`+codexNotice+`'
read a; echo "$a" >> "$CODEX_HOME/asked"
read a; echo "$a" >> "$CODEX_HOME/asked"
echo '`+codexLimits+`'
while read a; do :; done
echo ended >> "$CODEX_HOME/asked"
`)
	l, err := s.ReadCodexLimits(context.Background(), home)
	if err != nil {
		t.Fatal(err)
	}
	if l.Val("planType") != "pro" || l.Val("primary").(*jsonx.Object).Val("usedPercent") != 3.0 {
		t.Errorf("%v", l)
	}
	b, _ := os.ReadFile(filepath.Join(home, "asked"))
	asked := string(b)
	for _, want := range []string{`"initialize"`, `"initialized"`, `"account/rateLimits/read"`, "ended"} {
		if !strings.Contains(asked, want) {
			t.Errorf("no %s in\n%s", want, asked)
		}
	}
}

func TestReadCodexLimitsFails(t *testing.T) {
	for name, c := range map[string]struct{ body, want string }{
		"signed out": {"read a; echo '" + codexHello + `'; read a; read a; echo '{"error":{"code":-32600,"message":"codex account authentication required to read rate limits"},"id":2}'; while read a; do :; done`, "authentication required"},
		"too old":    {"echo 'error: unrecognized subcommand' >&2; exit 2", ""},
		"silent":     {"while read a; do :; done", "deadline"},
	} {
		t.Run(name, func(t *testing.T) {
			s, home := codexScript(t, c.body)
			s.Timeout = 5 * time.Second
			if name == "silent" {
				s.Timeout = 300 * time.Millisecond
			}
			start := time.Now()
			l, err := s.ReadCodexLimits(context.Background(), home)
			if l != nil || err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%v, %v", l, err)
			}
			if d := time.Since(start); d > 4*time.Second {
				t.Errorf("took %v", d)
			}
		})
	}
	s, home := codexScript(t, "")
	s.Host.Getenv = func(string) string { return t.TempDir() }
	if s.Host.FindCommand("codex") == "" { // unless this computer has one in a usual place
		if _, err := s.ReadCodexLimits(context.Background(), home); err == nil {
			t.Error("no codex, no error")
		}
	}
}
