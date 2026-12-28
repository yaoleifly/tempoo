package remotehosts

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// fakeSSH runs the remote command locally for a *-ok target, and plays a
// failure for the others; it logs its argv.
const fakeSSH = `#!/bin/sh
printf "%s\n" "$*" >> "$FAKE_SSH_LOG"
tgt=; prev=
for a; do tgt=$prev; prev=$a; done
case "$tgt" in
*-ok) exec /bin/sh -c "$prev" ;;
*-down) echo "ssh: connect to host down port 22: Connection refused" >&2; exit 255 ;;
*-deny) echo "u@deny: Permission denied (publickey)." >&2; exit 255 ;;
*-bare255) exit 255 ;;
*-motd) echo "  welcome  " >&2; exit 0 ;;
*-exit3) echo " boom " >&2; exit 3 ;;
esac
exit 1
`

const sshSchema = `
CREATE TABLE remote_hosts (id TEXT PRIMARY KEY, name TEXT NOT NULL, ssh_target TEXT NOT NULL, port INTEGER, identity_file TEXT, source TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE workspaces (id TEXT PRIMARY KEY, remote_host_id TEXT);
`

func TestB57SSH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh fake")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "ssh")
	os.WriteFile(bin, []byte(fakeSSH), 0o755)
	logf := filepath.Join(dir, "log")
	t.Setenv("ALMA_SSH_BIN", bin)
	t.Setenv("FAKE_SSH_LOG", logf)
	t.Setenv("ALMA_USER_DATA_DIR", filepath.Join(dir, "ud"))
	home := filepath.Join(dir, "home")
	os.MkdirAll(filepath.Join(home, "proj", "sub dir"), 0o755)
	os.WriteFile(filepath.Join(home, "proj", "a.txt"), nil, 0o644)
	os.WriteFile(filepath.Join(home, "proj", ".hidden"), nil, 0o644)
	t.Setenv("HOME", home)

	db := routetest.DB(t, sshSchema)
	for _, h := range [][]any{{"ok", "h-ok", 2222, "/k/id"}, {"down", "h-down", nil, nil}, {"deny", "h-deny", nil, nil},
		{"bare", "h-bare255", nil, nil}, {"motd", "h-motd", nil, nil}, {"x3", "h-exit3", nil, nil}} {
		if _, err := db.Exec(`INSERT INTO remote_hosts VALUES (?, ?, ?, ?, ?, 'manual', 'x', 'x')`, h[0], "N"+h[0].(string), h[1], h[2], h[3]); err != nil {
			t.Fatal(err)
		}
	}
	var reports []string
	reg := router.New("")
	svc := &Service{DB: func() *sql.DB { return db }, Report: func(_ context.Context, id string, marks []any, info any) error {
		reports = append(reports, id+" "+jsonx.MarshalString(marks)+" "+jsonx.MarshalString(info))
		return nil
	}}
	svc.register(reg)
	norm := func(s string) string {
		s = strings.ReplaceAll(s, home, "<home>")
		return s
	}
	do := func(method, target string) string {
		t.Helper()
		rec, err := routetest.Do(t, reg, method, target, "")
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		return norm(rec.Body.String())
	}
	take := func() string { s := norm(strings.Join(reports, "\n")); reports = nil; return s }

	got := do("POST", "/api/remote-hosts/ok/test")
	if !strings.HasPrefix(got, `{"ok":true,"latencyMs":`) || !strings.Contains(got, `"info":{"home":"<home>","platform":"`+map[string]string{"darwin": "Darwin", "linux": "Linux"}[runtime.GOOS]+`"`) {
		t.Fatalf("ok %s", got)
	}
	if r := take(); !strings.HasPrefix(r, `ok [{"state":"connected","latencyMs":`) || !strings.Contains(r, `{"home":"<home>"`) {
		t.Fatalf("ok report %s", r)
	}
	b, _ := os.ReadFile(logf)
	// First the check for a signed-in connection to share, then the run.
	if want := "-o ControlPath=" + filepath.Join(dir, "ud", "ssh-cm", "%C") + " -O check -p 2222 h-ok\n"; !strings.HasPrefix(string(b), want) {
		t.Fatalf("check argv %s", b)
	}
	b = b[strings.IndexByte(string(b), '\n')+1:]
	if want := "-o ConnectTimeout=10 -o ServerAliveInterval=15 -o ServerAliveCountMax=4 -o StrictHostKeyChecking=accept-new -o BatchMode=yes -o ControlMaster=auto -o ControlPath=" +
		filepath.Join(dir, "ud", "ssh-cm", "%C") + " -o ControlPersist=600 -p 2222 -i /k/id h-ok sh -c 'printf %s\\\\n "; !strings.HasPrefix(string(b), want) {
		t.Fatalf("argv %s", b)
	}
	if st, err := os.Stat(filepath.Join(dir, "ud", "ssh-cm")); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("cm dir %v", err)
	}

	for _, c := range []struct{ id, body, report string }{
		{"down", `"error":"SSH connection to Ndown failed: ssh: connect to host down port 22: Connection refused — the host is unreachable (network down, VPN off, or sshd not running)."}`,
			`down [{"state":"error","error":"ssh: connect to host down port 22: Connection refused"},{"state":"error","error":"SSH connection to Ndown failed: ssh: connect to host down port 22: Connection refused — the host is unreachable (network down, VPN off, or sshd not running)."}] null`},
		{"deny", `"error":"SSH connection to Ndeny failed: u@deny: Permission denied (publickey). — authentication failed.`, ""},
		{"bare", `"error":"SSH connection to Nbare failed: SSH connection failed"}`, ""},
		{"motd", `"error":"welcome"}`, `motd [{"state":"error","error":"welcome"}] null`},
	} {
		got := do("POST", "/api/remote-hosts/"+c.id+"/test")
		if !strings.HasPrefix(got, `{"ok":false,"latencyMs":`) || !strings.Contains(got, c.body) {
			t.Fatalf("%s: %s", c.id, got)
		}
		if r := take(); c.report != "" && r != c.report {
			t.Fatalf("%s report %s", c.id, r)
		}
	}
	if got := do("POST", "/api/remote-hosts/nope/test"); got != `{"error":"Remote host not found"}` {
		t.Fatal(got)
	}

	// Browse.
	if got, want := do("GET", "/api/remote-hosts/ok/browse?path=~/proj"), `{"path":"<home>/proj","parent":"<home>","entries":[{"name":".hidden","isDirectory":false},{"name":"a.txt","isDirectory":false},{"name":"sub dir","isDirectory":true}]}`; got != want {
		t.Fatalf("browse %s", got)
	}
	if r := take(); r != `ok [{"state":"connected"}] null` {
		t.Fatalf("browse report %s", r)
	}
	if got := do("GET", "/api/remote-hosts/ok/browse?path=a&path=b"); !strings.HasPrefix(got, `{"path":"<home>","parent":"`) {
		t.Fatalf("two paths: home %s", got)
	}
	if got := do("GET", "/api/remote-hosts/ok/browse?path=/"); !strings.HasPrefix(got, `{"path":"/","parent":null,`) {
		t.Fatalf("root %s", got)
	}
	take()
	if got := do("GET", "/api/remote-hosts/ok/browse?path=~/nope"); got != `{"error":"Directory not found on remote host: ~/nope"}` {
		t.Fatalf("missing %s", got)
	}
	if r := take(); r != "" {
		t.Fatalf("missing marks nothing: %s", r)
	}
	if got := do("GET", "/api/remote-hosts/x3/browse"); got != `{"error":"boom"}` {
		t.Fatalf("exit3 %s", got)
	}
	if got := do("GET", "/api/remote-hosts/down/browse?path=/x"); !strings.HasPrefix(got, `{"error":"SSH connection to Ndown failed: `) {
		t.Fatalf("down browse %s", got)
	}
	if r := take(); r != `down [{"state":"error","error":"ssh: connect to host down port 22: Connection refused"}] null` {
		t.Fatalf("down browse report %s", r)
	}
	if _, err := routetest.Do(t, reg, "GET", "/api/remote-hosts/ok/browse?path[a]=1", ""); err == nil {
		t.Fatal("qs object should defer")
	}

	t.Setenv("ALMA_SSH_BIN", filepath.Join(dir, "missing"))
	if got := do("POST", "/api/remote-hosts/ok/test"); !strings.Contains(got, `"error":"The `+"`ssh`"+` binary was not found on this machine. Install OpenSSH client to use remote projects."}`) {
		t.Fatalf("enoent %s", got)
	}
}

func TestB57Helpers(t *testing.T) {
	for in, want := range map[string]string{"/a/b": "/a", "/a": "/", "/": "/", "a": ".", "a/b/": "a", "//a": "//", "": ".", "/a//b": "/a/", "a/b//": "a"} {
		if got := posixDirname(in); got != want {
			t.Errorf("dirname(%q) = %q want %q", in, got, want)
		}
	}
	if got := remoteCdExpr("~/it's"); got != `cd "$HOME"/'it'\''s'` {
		t.Fatal(got)
	}
	if got := classifySshError("Could not resolve hostname x"); !strings.HasSuffix(got, "check the host name / your network.") {
		t.Fatal(got)
	}
	if got := classifySshError("Host key verification failed."); !strings.HasSuffix(got, "update ~/.ssh/known_hosts.") {
		t.Fatal(got)
	}
}

// slowSSH plays the hosts the timeouts are about: a master is up while
// $FAKE_SSH_MASTER exists; *-slow never answers, *-signin signs in after
// 0.5s and then never answers, *-win is a Windows OpenSSH whose shell is
// cmd.
const slowSSH = `#!/bin/sh
printf "%s\n" "$*" >> "$FAKE_SSH_LOG"
case " $* " in
*" -O check "*) [ -f "$FAKE_SSH_MASTER" ] && exit 0; exit 255 ;;
*" -O exit "*) rm -f "$FAKE_SSH_MASTER"; exit 0 ;;
esac
tgt=; prev=
for a; do tgt=$prev; prev=$a; done
case "$tgt" in
*-slow) exec sleep 5 ;;
*-signin) sleep 0.5; : > "$FAKE_SSH_MASTER"; exec sleep 5 ;;
*-win)
	case "$prev" in powershell*) echo __ALMA_WIN__; exit 0 ;; esac
	echo "'sh' is not recognized as an internal or external command," >&2; exit 1 ;;
esac
exit 1
`

// TestSSHTimeoutPhases: a run that has to sign in gets signInGrace more,
// and a timeout says where it got to and what to do (Discord: signalhill);
// a Windows host is named as one (Discord: tangcuyu).
func TestSSHTimeoutPhases(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh fake")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "ssh")
	os.WriteFile(bin, []byte(slowSSH), 0o755)
	logf, master := filepath.Join(dir, "log"), filepath.Join(dir, "master")
	t.Setenv("ALMA_SSH_BIN", bin)
	t.Setenv("FAKE_SSH_LOG", logf)
	t.Setenv("FAKE_SSH_MASTER", master)
	t.Setenv("ALMA_USER_DATA_DIR", filepath.Join(dir, "ud"))
	defer func(g time.Duration) { signInGrace = g }(signInGrace)
	signInGrace = 1500 * time.Millisecond
	const timeout = 300 * time.Millisecond

	run := func(h host) (time.Duration, string, marks) {
		t.Helper()
		var st marks
		start := time.Now()
		_, err := execOnHost(h, "true", timeout, &st)
		if err == nil {
			t.Fatalf("%s: no timeout", h.target)
		}
		return time.Since(start), err.Error(), st
	}

	// A timeout resets the connection: `ssh -O exit`, in the background.
	waitReset := func() {
		t.Helper()
		for i := 0; i < 100; i++ {
			if _, err := os.Stat(master); err != nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("the master was not reset")
	}

	// No master: still signing in when the longer budget runs out.
	el, msg, st := run(host{name: "box", target: "u@h-slow", port: float64(2222)})
	if el < timeout+signInGrace || !strings.Contains(msg, "Connecting to box over SSH timed out after 2s: sign-in didn't finish") ||
		!strings.Contains(msg, "Run `ssh -p 2222 u@h-slow` in a terminal") || !strings.Contains(msg, "UseDNS no") {
		t.Fatalf("sign-in: %v %s", el, msg)
	}
	if got := jsonx.MarshalString([]any(st)); got != `[{"state":"error","error":"SSH sign-in timed out after 2s"}]` {
		t.Fatalf("sign-in mark %s", got)
	}

	// Signed in during the run, then the command hung: the command's fault.
	if _, msg, _ := run(host{name: "box", target: "u@h-signin"}); !strings.Contains(msg, "connected, but the command didn't finish") {
		t.Fatalf("signed in, then hung: %s", msg)
	}
	waitReset()

	// A master already up: no grace, and the connection is reset.
	os.WriteFile(master, nil, 0o644)
	el, msg, _ = run(host{name: "box", target: "u@h-slow"})
	if el >= timeout+signInGrace/2 || !strings.Contains(msg, "SSH command on box timed out after 0s: connected, but the command didn't finish. Alma has reset the connection") {
		t.Fatalf("command: %v %s", el, msg)
	}
	waitReset()

	// A Windows host: browse and test say so instead of "Directory not found".
	win := host{name: "pc", target: "me@h-win"}
	var st2 marks
	if _, err := browseDirectory(win, "", &st2); err == nil || !strings.HasPrefix(err.Error(), "pc is a Windows computer: SSH remote projects run sh scripts there") {
		t.Fatalf("windows browse: %v", err)
	}
	res, _ := testConnection(win, &st2)
	if e, _ := res.Get("error"); !strings.Contains(e.(string), "pair it under Remote Access") {
		t.Fatalf("windows test: %s", jsonx.MarshalString(res))
	}
	b, _ := os.ReadFile(logf)
	if !strings.Contains(string(b), "me@h-win powershell -NoProfile -NonInteractive -EncodedCommand VwByAGkAdABlAC0ATwB1AHQAcAB1AHQAIABfAF8AQQBMAE0AQQBfAFcASQBOAF8AXwA=") {
		t.Fatalf("probe argv %s", b)
	}
}

func TestBrowseScript(t *testing.T) {
	if got := browseScript("~/a b"); got != `if cd "$HOME"/'a b' 2>/dev/null; then pwd; echo __ALMA_LS__; ls -1Ap 2>/dev/null; else echo __ALMA_NODIR__; exit 90; fi` {
		t.Fatal(got)
	}
}

func TestIndependentSSHTimeoutNeverResetsTheSharedMaster(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh fake")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "ssh")
	logf := filepath.Join(dir, "log")
	master := filepath.Join(dir, "master")
	os.WriteFile(bin, []byte(slowSSH), 0o755)
	os.WriteFile(master, nil, 0o600)
	t.Setenv("ALMA_SSH_BIN", bin)
	t.Setenv("FAKE_SSH_LOG", logf)
	t.Setenv("FAKE_SSH_MASTER", master)
	defer func(g time.Duration) { signInGrace = g }(signInGrace)
	signInGrace = 0
	for _, alone := range []bool{false, true} {
		os.Remove(logf)
		var st marks
		_, _, _, err := execOnHostRaw(host{name: "box", target: "u@h-slow", port: float64(2222), identity: "/key"}, "true", nil, time.Second, &st, sshOptions{independent: true, alone: alone})
		if err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Fatal(err)
		}
		if strings.Contains(err.Error(), "reset the connection") {
			t.Fatal("independent timeout claims a shared reset")
		}
		if _, err := os.Stat(master); err != nil {
			t.Fatal("file-helper startup timeout killed shared master")
		}
		b, readErr := os.ReadFile(logf)
		if strings.Contains(string(b), "-O exit") ||
			strings.Contains(string(b), "ControlMaster=no -o ControlPath=none -p 2222 -i /key") != alone ||
			strings.Contains(string(b), "ControlMaster=auto") == alone {
			t.Fatalf("alone=%v: log=%q read=%v timeout=%v", alone, b, readErr, err)
		}
	}
}
