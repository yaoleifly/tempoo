package iabchrome

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func envOf(kv map[string]string) func(string) string {
	return func(k string) string { return kv[k] }
}

func TestAddress(t *testing.T) {
	for in, want := range map[string]string{
		"example.com":               "https://example.com",
		" example.com/a?b=c ":       "https://example.com/a?b=c",
		"http://example.com":        "http://example.com",
		"//example.com/x":           "https://example.com/x",
		"localhost:3000/a":          "http://localhost:3000/a",
		"app.localhost":             "http://app.localhost",
		"127.0.0.1:8080":            "http://127.0.0.1:8080",
		"[::1]:8080/x":              "http://[::1]:8080/x",
		"192.168.1.4":               "http://192.168.1.4",
		"example.com:8443":          "https://example.com:8443",
		"/srv/a b/index.html":       "file:///srv/a%20b/index.html",
		"about:blank":               "about:blank",
		"data:text/html,<b>x</b>":   "data:text/html,<b>x</b>",
		"localhost.example.com":     "https://localhost.example.com",
		"example.com?to=localhost":  "https://example.com?to=localhost",
		"example.com#http://x.test": "example.com#http://x.test",
	} {
		if got, err := address(in); err != nil || got != want {
			t.Errorf("address(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := address("  "); err == nil {
		t.Error("no address was taken")
	}
}

func TestFileNames(t *testing.T) {
	res := func(addr, disposition string) *http.Response {
		u, _ := url.Parse(addr)
		h := http.Header{}
		if disposition != "" {
			h.Set("Content-Disposition", disposition)
		}
		return &http.Response{Header: h, Request: &http.Request{URL: u}}
	}
	for _, c := range []struct{ addr, disposition, want string }{
		{"https://a.test/x/report.pdf?v=2", "", "report.pdf"},
		{"https://a.test/x", `attachment; filename="q 3.csv"`, "q 3.csv"},
		{"https://a.test/", "", "download"},
		{"https://a.test", "attachment", "download"},
	} {
		if got := fileName(res(c.addr, c.disposition)); got != c.want {
			t.Errorf("fileName(%s, %s) = %q, want %q", c.addr, c.disposition, got, c.want)
		}
	}
	for in, want := range map[string]string{"": "page", "Q3 report (final).v2": "Q3_report_final_.v2", "周报": "_", strings.Repeat("a", 90): strings.Repeat("a", 80)} {
		if got := exportName(in); got != want {
			t.Errorf("exportName(%q) = %q, want %q", in, got, want)
		}
	}
}

// A site names its own downloads; no name leaves the folder asked for.
func TestOutPathStaysInTheFolder(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	for _, c := range []struct{ out, name, want string }{
		{"", "a.txt", "Downloads/a.txt"},
		{"", "../../.ssh/authorized_keys", "Downloads/.._.._.ssh_authorized_keys"},
		{"", `..\..\x.txt`, "Downloads/.._.._x.txt"},
		{"", "..", "Downloads/download"},
		{"", "", "Downloads/download"},
		{dir, "a.txt", "a.txt"},
		{dir + "/new/", "a.txt", "new/a.txt"},
		{dir + "/b.txt", "a.txt", "b.txt"},
	} {
		got, err := outPath(c.out, c.name)
		if want := filepath.Join(dir, filepath.FromSlash(c.want)); err != nil || got != want {
			t.Errorf("outPath(%q, %q) = %q, %v; want %q", c.out, c.name, got, err, want)
		}
	}
}

func TestSaveIsWholeOrNothing(t *testing.T) {
	dir := t.TempDir()
	to := filepath.Join(dir, "a.txt")
	if n, err := save(to, strings.NewReader("hello")); err != nil || n != 5 {
		t.Fatal(n, err)
	}
	if _, err := save(to, failing{}); err == nil {
		t.Fatal("a broken download was kept")
	}
	if b, _ := os.ReadFile(to); string(b) != "hello" {
		t.Fatalf("the file before was lost: %q", b)
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Fatalf("left behind: %v", left)
	}
}

type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, os.ErrClosed }

func TestBypassList(t *testing.T) {
	if got := bypassList(" localhost, .corp.test ,,10.0.0.0/8"); got != "localhost;*.corp.test;10.0.0.0/8" {
		t.Fatal(got)
	}
	if got := bypassList(""); got != "" {
		t.Fatal(got)
	}
}

// What the owner keeps in the server's environment stays there.
func TestChildEnvLeavesKeysOut(t *testing.T) {
	got := childEnv([]string{
		"HOME=/h", "PATH=/bin", "LC_ALL=C", "XDG_CONFIG_HOME=/c", "https_proxy=http://p:1",
		"OPENAI_API_KEY=k", "ALMA_RELAY_TOKEN=k", "AWS_SECRET_ACCESS_KEY=k", "LD_PRELOAD=/x.so",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus",
	})
	want := []string{"HOME=/h", "PATH=/bin", "LC_ALL=C", "XDG_CONFIG_HOME=/c", "https_proxy=http://p:1", "DBUS_SESSION_BUS_ADDRESS=disabled:"}
	if !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}

func TestOff(t *testing.T) {
	for v, want := range map[string]bool{"0": true, " FALSE ": true, "no": true, "off": true, "": false, "1": false} {
		if got := Off(envOf(map[string]string{EnvOn: v})); got != (want || !supported) {
			t.Errorf("Off(%q) = %v", v, got)
		}
	}
}

func TestFindBrowser(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the folders of a Linux system")
	}
	dir := t.TempDir()
	put := func(p, body string, mode os.FileMode) string {
		p = filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	named := put("own/my-chrome", "#!/bin/sh\n", 0o755)
	plain := put("own/notes.txt", "x", 0o644)
	if got := findBrowser(envOf(map[string]string{EnvPath: named})); got != named {
		t.Fatalf("the named browser: %q", got)
	}
	for _, p := range []string{plain, filepath.Join(dir, "own"), filepath.Join(dir, "missing")} {
		if got := findBrowser(envOf(map[string]string{EnvPath: p, "PATH": filepath.Dir(named)})); got != "" {
			t.Fatalf("%s can't run, and %q was taken in its place", p, got)
		}
	}
	// A plain browser before Ubuntu's script for the snap, whatever the order.
	put("a/google-chrome-stable", "#!/bin/sh\nexec /snap/bin/chromium \"$@\"\n", 0o755)
	real := put("b/google-chrome-stable", "#!/bin/sh\n", 0o755)
	if got := findBrowser(envOf(map[string]string{"PATH": filepath.Join(dir, "a") + ":" + filepath.Join(dir, "b")})); got != real {
		t.Fatalf("got %q, want %q", got, real)
	}
	// Playwright's newest, by number and not by name.
	put("pw/chromium-999/chrome-linux/chrome", "", 0o755)
	newest := put("pw/chromium-1200/chrome-linux64/chrome", "", 0o755)
	put("pw/chromium_headless_shell-1300/chrome-linux/chrome", "", 0o755)
	if got := playwrightBrowser(envOf(map[string]string{"PLAYWRIGHT_BROWSERS_PATH": filepath.Join(dir, "pw")})); got != newest {
		t.Fatalf("got %q, want %q", got, newest)
	}
}

// Without a browser to run, the answer says what to do; nothing is started.
func TestNoBrowserSaysWhatToDo(t *testing.T) {
	if !supported {
		t.Skip("no browser of its own on this system")
	}
	missing := filepath.Join(t.TempDir(), "chrome")
	b := New(Config{Dir: t.TempDir(), Env: envOf(map[string]string{EnvPath: missing}), Logf: t.Logf})
	defer b.Close()
	in := jsonx.NewObject()
	in.Set("url", "example.com")
	in.Set("thread", "t1")
	status, out := b.Request(context.Background(), "navigate", in)
	o, _ := jsonx.AsObject(out)
	if msg := text(o.Val("error")); status != 500 || !strings.Contains(msg, EnvPath) || !strings.Contains(msg, missing) {
		t.Fatalf("%d %s", status, jsonx.MarshalString(out))
	}
	if n := len(b.Targets()); n != 0 {
		t.Fatalf("%d pages of a browser that never ran", n)
	}
	// Nothing is open: an op on a page says so, and starts nothing either.
	if status, out = b.Request(context.Background(), "click", in); status != 200 || !strings.Contains(jsonx.MarshalString(out), errNoPage.Error()) {
		t.Fatalf("%d %s", status, jsonx.MarshalString(out))
	}
	if status, _ = b.Request(context.Background(), "nonsense", in); status != 404 {
		t.Fatal(status)
	}
}

func TestStartErrorsSayWhatToDo(t *testing.T) {
	for stderr, want := range map[string]string{
		"[1:1:ERROR] Running as root without --no-sandbox is not supported.\n":              "another user",
		"[1:1:FATAL:zygote_host_impl_linux.cc(128)] No usable sandbox! \n":                  "AppArmor",
		"/x/chrome: error while loading shared libraries: libnss3.so: cannot open shared\n": "libnss3.so",
		"line one\nline two\n": "line two",
		"":                     "file does not exist",
	} {
		if got := startError("/x/chrome", os.ErrNotExist, stderr).Error(); !strings.Contains(got, want) {
			t.Errorf("%q: %s", stderr, got)
		}
	}
}

// A container made anew finds the lock of its old host name in the profile.
func TestFreeProfileOfAnotherHost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no lock of that kind")
	}
	dir := t.TempDir()
	if err := os.Symlink("old-container-7", filepath.Join(dir, "SingletonLock")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Cookies"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := freeProfile(dir); err != nil {
		t.Fatal(err)
	}
	left, _ := os.ReadDir(dir)
	if len(left) != 1 || left[0].Name() != "Cookies" {
		t.Fatal(left)
	}
}
