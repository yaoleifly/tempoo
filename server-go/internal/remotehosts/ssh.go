package remotehosts

// B57: POST /api/remote-hosts/:id/test and GET /api/remote-hosts/:id/browse
// run the system ssh from Go (testConnection, browseDirectory and
// execOnHost in electron/remote/remoteHostService.ts). Each host's
// connection status stays in Node's remoteHostService, which the exec
// layers there share: every markStatus a run makes is replayed there, in
// order, before the answer (Report), so remote_host_status broadcasts and
// GET /api/remote-hosts read the same transitions.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

const controlPersistSeconds = 600

// sshBin is sshBin(): ALMA_SSH_BIN or the ssh on PATH.
func sshBin() string {
	if b := os.Getenv("ALMA_SSH_BIN"); b != "" {
		return b
	}
	return "ssh"
}

// controlSocketDir is controlSocketDir(): ssh-cm under ALMA_USER_DATA_DIR or
// ~/.config/alma, created 0700 (an unusable dir is left for ssh to report).
func controlSocketDir() string {
	base := os.Getenv("ALMA_USER_DATA_DIR")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".config", "alma")
	}
	dir := filepath.Join(base, "ssh-cm")
	_ = os.MkdirAll(dir, 0o700)
	return dir
}

type host struct {
	name, target, identity string
	port                   any // number or nil
}

func portArg(v any) (string, bool) {
	f, ok := v.(float64)
	if !ok || f == 0 || math.IsNaN(f) {
		return "", false
	}
	return strconv.FormatFloat(f, 'f', -1, 64), true
}

// sshMux is whether runs share a ControlMaster connection: not on Windows,
// whose OpenSSH has none.
func sshMux() bool { return runtime.GOOS != "windows" }

// sshOptions are a file helper's runs. They share the signed-in connection
// like any other run (a security key is touched once per host, not once per
// run), and on a timeout leave it open: it may carry live chats.
type sshOptions struct {
	independent bool // never reset the shared connection
	alone       bool // sign in on a connection of its own (the retry of a start)
}

// buildSshArgs is buildSshArgs(host) for a non-tty run.
func buildSshArgs(h host, opts ...sshOptions) []string {
	args := []string{"-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=4", "-o", "StrictHostKeyChecking=accept-new", "-o", "BatchMode=yes"}
	if sshMux() {
		if len(opts) > 0 && opts[0].alone {
			// Said out loud, so ~/.ssh/config cannot share it either.
			args = append(args, "-o", "ControlMaster=no", "-o", "ControlPath=none")
		} else {
			args = append(args, "-o", "ControlMaster=auto", "-o", "ControlPath="+filepath.Join(controlSocketDir(), "%C"), "-o", "ControlPersist="+strconv.Itoa(controlPersistSeconds))
		}
	}
	if p, ok := portArg(h.port); ok {
		args = append(args, "-p", p)
	}
	if h.identity != "" {
		args = append(args, "-i", h.identity)
	}
	return args
}

// shq is shq(): one POSIX single-quoted word.
func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// remoteCdExpr is remoteCdExpr(): ~ goes through "$HOME".
func remoteCdExpr(p string) string {
	if p == "~" || p == "" {
		return `cd "$HOME"`
	}
	if strings.HasPrefix(p, "~/") {
		return `cd "$HOME"/` + shq(p[2:])
	}
	return "cd " + shq(p)
}

// classifySshError is classifySshError().
func classifySshError(message string) string {
	m := strings.ToLower(message)
	switch {
	case strings.Contains(m, "permission denied"):
		return message + " — authentication failed. Remote projects require key-based auth (password prompts are disabled); check ssh-agent / IdentityFile for this host."
	case strings.Contains(m, "host key verification failed"):
		return message + " — the host key changed. Verify the server and update ~/.ssh/known_hosts."
	case strings.Contains(m, "could not resolve hostname"):
		return message + " — check the host name / your network."
	case strings.Contains(m, "connection refused") || strings.Contains(m, "connection timed out") || strings.Contains(m, "timed out"):
		return message + " — the host is unreachable (network down, VPN off, or sshd not running)."
	}
	return message
}

// marks collects the markStatus calls a run makes, for Report.
type marks []any

func (m *marks) add(state string, set func(o *jsonx.Object)) {
	o := jsonx.NewObject()
	o.Set("state", state)
	if set != nil {
		set(o)
	}
	*m = append(*m, o)
}

func (m *marks) fail(msg string) {
	m.add("error", func(o *jsonx.Object) { o.Set("error", msg) })
}

type execResult struct {
	stdout, stderr string
	code           int
}

// masterCtl is `ssh -O <op>` on the host's ControlMaster socket.
func masterCtl(ctx context.Context, h host, op string) *exec.Cmd {
	args := []string{"-o", "ControlPath=" + filepath.Join(controlSocketDir(), "%C"), "-O", op}
	if p, ok := portArg(h.port); ok {
		args = append(args, "-p", p)
	}
	return exec.CommandContext(ctx, sshBin(), append(args, h.target)...)
}

// resetControlMaster is resetControlMaster(): `ssh -O exit` on the host's
// socket, given 5s; nothing on Windows.
func resetControlMaster(h host) {
	if !sshMux() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if masterCtl(ctx, h, "exit").Run() == nil || ctx.Err() == nil {
		fmt.Fprintf(os.Stderr, "[Remote] Reset ControlMaster for host %s\n", h.name)
	}
}

// masterUp is masterUp(): whether the host has a signed-in ControlMaster
// (`ssh -O check`, given 3s). The master opens its socket only once
// sign-in is done, so a run that started without one is still signing in
// while there is none.
func masterUp(h host) bool {
	if !sshMux() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return masterCtl(ctx, h, "check").Run() == nil
}

// signInGrace is the time a run that has to sign in first gets on top of
// its own. Signing in can take a while, and once: approving the key in an
// SSH agent (1Password, Secretive), touching a security key, a server that
// looks the client's address up (UseDNS) before it answers. A run killed
// in the middle takes the master-to-be with it, so a budget meant for the
// command alone failed every time on such a host, never getting to the
// connection the next runs would share (Discord: signalhill).
var signInGrace = 25 * time.Second

// sshCommandLine is how the user runs ssh to the host in a terminal.
func sshCommandLine(h host) string {
	if p, ok := portArg(h.port); ok {
		return "ssh -p " + p + " " + h.target
	}
	return "ssh " + h.target
}

// sshTimeout is sshTimeout(): what a timed-out run says, by where it got
// to: signing in (no master yet), connected (a master), or either (no
// ControlMaster on Windows).
func sshTimeout(h host, secs int, phase string) (mark, msg string) {
	try := sshCommandLine(h)
	switch phase {
	case "sign-in":
		return fmt.Sprintf("SSH sign-in timed out after %ds", secs),
			fmt.Sprintf("Connecting to %s over SSH timed out after %ds: sign-in didn't finish. Run `%s` in a terminal to see what it waits for: approve the key in your SSH agent (1Password, Secretive), touch your security key, or set up key sign-in if it asks for a password. If it is only slow, the server is probably looking up your address; `UseDNS no` in its sshd_config fixes that.", h.name, secs, try)
	case "command":
		return fmt.Sprintf("SSH command timed out after %ds", secs),
			fmt.Sprintf("SSH command on %s timed out after %ds: connected, but the command didn't finish. Alma has reset the connection, so try again. If it keeps happening, look for slow commands in the remote shell's startup files (~/.bashrc, ~/.zshenv, config.fish) or a slow network folder.", h.name, secs)
	}
	return fmt.Sprintf("SSH command timed out after %ds", secs),
		fmt.Sprintf("SSH command on %s timed out after %ds. Run `%s` in a terminal: if it waits to sign in (a password, a key approval, a security key), set up key sign-in that needs no prompt; if it is only slow, try `UseDNS no` in the server's sshd_config and look for slow commands in the remote shell's startup files.", h.name, secs, try)
}

// execOnHost is execOnHost(): `sh -c '<script>'` on the host, killed after
// timeout; ssh's own 255 is a failed connection.
func execOnHost(h host, script string, timeout time.Duration, st *marks) (execResult, error) {
	out, errb, code, err := execOnHostRaw(h, script, nil, timeout, st)
	if err != nil {
		return execResult{}, err
	}
	return execResult{stdout: jsonx.DecodeUTF8(out), stderr: jsonx.DecodeUTF8(errb), code: code}, nil
}

// execOnHostRaw is execOnHost with opts.stdin (nil: none) and the raw
// stdout/stderr bytes.
func execOnHostRaw(h host, script string, stdin []byte, timeout time.Duration, st *marks, opts ...sshOptions) (stdout, stderr []byte, code int, err error) {
	return runOnHost(h, "sh -c "+shq(script), stdin, timeout, st, opts...)
}

// runOnHost is runOnHost(): remote, as the host's own shell reads it. A run
// with no signed-in connection to share gets signInGrace more.
func runOnHost(h host, remote string, stdin []byte, timeout time.Duration, st *marks, opts ...sshOptions) (stdout, stderr []byte, code int, err error) {
	var o sshOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	signingIn := o.alone || !masterUp(h)
	budget := timeout
	if signingIn {
		budget += signInGrace
	}
	args := append(buildSshArgs(h, opts...), h.target, remote)
	cmd := exec.Command(sshBin(), args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return nil, nil, 0, errors.New("The `ssh` binary was not found on this machine. Install OpenSSH client to use remote projects.")
		}
		return nil, nil, 0, err
	}
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }()
	secs := int(math.Round(budget.Seconds()))
	select {
	case <-time.After(budget):
		phase := ""
		if sshMux() && !o.alone {
			if signingIn && !masterUp(h) {
				phase = "sign-in"
			} else if !o.independent {
				phase = "command" // says the connection was reset
			}
		}
		cmd.Process.Kill()
		mark, msg := sshTimeout(h, secs, phase)
		st.fail(mark)
		if !o.independent {
			go resetControlMaster(h)
		}
		return nil, nil, 0, errors.New(msg)
	case <-done:
	}
	code = cmd.ProcessState.ExitCode()
	if code == 255 {
		msg := jsonx.TrimJS(jsonx.DecodeUTF8(errb.Bytes()))
		if msg == "" {
			msg = "SSH connection failed"
		}
		st.fail(msg)
		return nil, nil, 0, fmt.Errorf("SSH connection to %s failed: %s", h.name, classifySshError(msg))
	}
	return out.Bytes(), errb.Bytes(), code, nil
}

// psEncoded is s for PowerShell's -EncodedCommand: UTF-16LE, base64.
func psEncoded(s string) string {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 0, 2*len(u))
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}

// windowsProbe is windowsProbe: a command a Windows OpenSSH runs whether
// its shell is cmd or PowerShell, printing __ALMA_WIN__.
var windowsProbe = "powershell -NoProfile -NonInteractive -EncodedCommand " + psEncoded(`Write-Output __ALMA_WIN__`)

// windowsHostError is windowsHostError(), for a host whose OpenSSH runs
// commands in cmd or PowerShell: the sh scripts every remote-project
// feature runs don't run there.
func windowsHostError(h host) error {
	return fmt.Errorf("%s is a Windows computer: SSH remote projects run sh scripts there, and its OpenSSH runs commands in cmd or PowerShell. To work on that PC, install Alma on it and pair it under Remote Access, or set OpenSSH's DefaultShell on it to Git Bash's bash.exe.", h.name)
}

// isWindowsHost is isWindowsHost(): asked after an sh script came back
// without its markers (cmd and PowerShell don't run it).
func isWindowsHost(h host) bool {
	var st marks // a probe's failure is not the host's status
	out, _, _, err := runOnHost(h, windowsProbe, nil, 15*time.Second, &st)
	return err == nil && bytes.Contains(out, []byte("__ALMA_WIN__"))
}

// testConnection is testConnection(): the answer, the marks and the
// RemoteHostInfo to cache (nil, none).
func testConnection(h host, st *marks) (*jsonx.Object, *jsonx.Object) {
	start := time.Now()
	ms := func() float64 { return float64(time.Since(start).Milliseconds()) }
	res := jsonx.NewObject()
	failed := func(lat float64, msg string) (*jsonx.Object, *jsonx.Object) {
		st.fail(msg)
		res.Set("ok", false)
		res.Set("latencyMs", lat)
		res.Set("error", msg)
		return res, nil
	}
	r, err := execOnHost(h, `printf %s\\n "__alma_ok__" "$HOME" "$(uname -s 2>/dev/null)" "$(hostname 2>/dev/null)"`, 15*time.Second, st)
	if err != nil {
		return failed(ms(), err.Error())
	}
	lat := ms()
	lines := strings.Split(r.stdout, "\n")
	ok := -1
	for i, l := range lines {
		if l == "__alma_ok__" {
			ok = i
			break
		}
	}
	if ok == -1 {
		if isWindowsHost(h) {
			return failed(lat, windowsHostError(h).Error())
		}
		msg := jsonx.TrimJS(r.stderr)
		if msg == "" {
			msg = "Unexpected response from remote shell"
		}
		return failed(lat, msg)
	}
	at := func(i int) string {
		if i < len(lines) {
			return lines[i]
		}
		return ""
	}
	info := jsonx.NewObject()
	info.Set("home", at(ok+1))
	info.Set("platform", jsonx.TrimJS(at(ok+2)))
	if hn := jsonx.TrimJS(at(ok + 3)); hn != "" {
		info.Set("hostname", hn)
	}
	st.add("connected", func(o *jsonx.Object) { o.Set("latencyMs", lat) })
	res.Set("ok", true)
	res.Set("latencyMs", lat)
	res.Set("info", info)
	return res, info
}

// posixDirname is path.posix.dirname().
func posixDirname(p string) string {
	if p == "" {
		return "."
	}
	abs := p[0] == '/'
	end := -1
	matched := true
	for i := len(p) - 1; i >= 1; i-- {
		if p[i] == '/' {
			if !matched {
				end = i
				break
			}
		} else {
			matched = false
		}
	}
	if end == -1 {
		if abs {
			return "/"
		}
		return "."
	}
	if abs && end == 1 {
		return "//"
	}
	return p[:end]
}

// browseScript is browseScript(): the folder's path, then its entries; a
// marker, not only the exit status, says the folder isn't there.
func browseScript(p string) string {
	return "if " + remoteCdExpr(p) + " 2>/dev/null; then pwd; echo __ALMA_LS__; ls -1Ap 2>/dev/null; else echo __ALMA_NODIR__; exit 90; fi"
}

// browseDirectory is browseDirectory(): the answer or the error Node throws.
func browseDirectory(h host, target string, st *marks) (*jsonx.Object, error) {
	p := target
	if p == "" {
		p = "~"
	}
	r, err := execOnHost(h, browseScript(p), 20*time.Second, st)
	if err != nil {
		return nil, err
	}
	if strings.Contains(r.stdout, "__ALMA_NODIR__") {
		return nil, fmt.Errorf("Directory not found on remote host: %s", p)
	}
	if !strings.Contains(r.stdout, "__ALMA_LS__") && isWindowsHost(h) {
		// cmd read the old `cd … || exit 90` as two commands and exited 90:
		// "Directory not found on remote host: ~" (Discord: tangcuyu).
		return nil, windowsHostError(h)
	}
	if r.code != 0 && !strings.Contains(r.stdout, "__ALMA_LS__") {
		msg := jsonx.TrimJS(r.stderr)
		if msg == "" {
			msg = fmt.Sprintf("Failed to list remote directory (exit %d)", r.code)
		}
		return nil, errors.New(msg)
	}
	parts := strings.Split(r.stdout, "__ALMA_LS__\n")
	hl := strings.Split(jsonx.TrimJS(parts[0]), "\n")
	resolved := hl[len(hl)-1]
	if resolved == "" {
		resolved = target
	}
	if resolved == "" {
		resolved = "/"
	}
	entries := []any{}
	for _, line := range strings.Split(strings.Join(parts[1:], ""), "\n") {
		line = strings.TrimRightFunc(line, jsonx.IsJSSpace)
		if line == "" {
			continue
		}
		e := jsonx.NewObject()
		dir := strings.HasSuffix(line, "/")
		e.Set("name", strings.TrimSuffix(line, "/"))
		e.Set("isDirectory", dir)
		entries = append(entries, e)
	}
	st.add("connected", nil)
	out := jsonx.NewObject()
	out.Set("path", resolved)
	if resolved == "/" {
		out.Set("parent", nil)
	} else {
		out.Set("parent", posixDirname(resolved))
	}
	out.Set("entries", entries)
	return out, nil
}

// hostByID is getRemoteHostById(id) (nil, not there).
func (s *Service) hostByID(id string) (*host, error) {
	return lookupHost(s.db(), id)
}

func lookupHost(db *sql.DB, id string) (*host, error) {
	if db == nil {
		return nil, errors.New("remotehosts: no database")
	}
	row, err := table.One(db, `WHERE "id" = ?`, id)
	if err != nil || row == nil {
		return nil, err
	}
	h := &host{port: row.Val("port")}
	h.name, _ = row.Val("name").(string)
	h.target, _ = row.Val("sshTarget").(string)
	h.identity, _ = row.Val("identityFile").(string)
	if strings.TrimSpace(h.name) == "" {
		h.name = h.target // getRemoteHost: a blank name is shown as the target
	}
	if t, p := splitSSHTarget(h.target); t != h.target {
		h.target = t
		if p > 0 {
			h.port = float64(p) // what was typed with the host wins over the port field
		}
	}
	if isSSHFlag(h.target) {
		return nil, errors.New(badSSHTarget)
	}
	return h, nil
}

const badSSHTarget = "sshTarget must be an ~/.ssh/config alias or user@host"

// isSSHFlag reports a target ssh would read as one of its own options, not as
// a computer: no host's name starts with "-".
func isSSHFlag(target string) bool {
	t, _ := splitSSHTarget(target)
	return strings.HasPrefix(strings.TrimSpace(t), "-")
}

var sshTargetPort = lazyre.New(`^(.*?)(?:\[([^\]]+)\]|([^:\[\]]+)):(\d{1,5})$`)

// splitSSHTarget is splitSshTarget(): a port typed into the target
// ("user@host:2222", "ssh://user@host:2222", an frp-mapped SSH) moves to
// the port — ssh took "host:2222" as a host name, "Could not resolve
// hostname" (Discord: Malpl3nalnk). An IPv6 literal keeps its colons
// unless bracketed ("[::1]:2222").
func splitSSHTarget(target string) (string, int) {
	t := strings.TrimSpace(target)
	if len(t) >= 6 && strings.EqualFold(t[:6], "ssh://") {
		t = strings.TrimRight(t[6:], "/")
	}
	m := sshTargetPort.FindStringSubmatch(t)
	if m == nil || (m[2] == "" && strings.Count(t, ":") > 1) {
		return t, 0
	}
	p, err := strconv.Atoi(m[4])
	if err != nil || p <= 0 || p >= 65536 {
		return t, 0
	}
	h := m[3]
	if m[2] != "" {
		h = m[2]
	}
	return m[1] + h, p
}

func (s *Service) report(r *http.Request, id string, st marks, info *jsonx.Object) error {
	if len(st) == 0 && info == nil {
		return nil
	}
	var inf any
	if info != nil {
		inf = info
	}
	return s.Report(r.Context(), id, []any(st), inf)
}

// POST /api/remote-hosts/:id/test
func (s *Service) test(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.db() == nil || s.Report == nil {
		return httpx.ErrDefer
	}
	id := router.Param(r, "id")
	h, err := s.hostByID(id)
	if err != nil {
		return httpx.ErrDefer
	}
	if h == nil {
		httpx.Error(w, r, http.StatusNotFound, "Remote host not found")
		return nil
	}
	var st marks
	res, info := testConnection(*h, &st)
	if err := s.report(r, id, st, info); err != nil {
		return httpx.ErrDefer
	}
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}

// browseQuery is req.query.path when it is one string ("" otherwise); ok
// is false for a query qs would read differently from url.ParseQuery.
func browseQuery(r *http.Request) (string, bool) {
	raw := r.URL.RawQuery
	if strings.Count(raw, "&") >= 999 || strings.Contains(raw, ";") {
		return "", false
	}
	v, err := url.ParseQuery(raw)
	if err != nil {
		return "", false
	}
	for k, vs := range v {
		if !utf8.ValidString(k) || strings.ContainsAny(k, "[]") {
			return "", false
		}
		for _, x := range vs {
			if !utf8.ValidString(x) {
				return "", false
			}
		}
	}
	if vs := v["path"]; len(vs) == 1 {
		return vs[0], true
	}
	return "", true
}

// GET /api/remote-hosts/:id/browse
func (s *Service) browse(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.db() == nil || s.Report == nil {
		return httpx.ErrDefer
	}
	target, ok := browseQuery(r)
	if !ok {
		return httpx.ErrDefer
	}
	id := router.Param(r, "id")
	h, err := s.hostByID(id)
	if err != nil {
		return httpx.ErrDefer
	}
	if h == nil {
		httpx.Error(w, r, http.StatusNotFound, "Remote host not found")
		return nil
	}
	var st marks
	res, berr := browseDirectory(*h, target, &st)
	if err := s.report(r, id, st, nil); err != nil {
		return httpx.ErrDefer
	}
	if berr != nil {
		httpx.Error(w, r, http.StatusInternalServerError, berr.Error())
		return nil
	}
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}
