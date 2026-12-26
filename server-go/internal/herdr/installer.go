package herdr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// installer.ts in Go: runs a tool's own official installer (Herdr Core's,
// Claude Code's, Codex's…) for someone who has never opened a terminal.
// The script is fetched, run with no terminal and nothing to answer, and
// its download is watched on disk for a real progress bar: the run's temp
// folder (TMPDIR, TMP, TEMP) is one Alma made, and the largest file
// appearing there is measured against the size the release says it has.
//
// A failure is an *InstallError: a sentence the user can act on, a code
// the apps word in their own language, and the run's whole output.

// InstallError is installer.ts InstallError. Code is one of network,
// region, checksum, disk, permission, timeout, unsupported, needs, failed.
type InstallError struct {
	Message string
	Code    string
	Log     string
}

func (e *InstallError) Error() string { return e.Message }

// InstallerSpec is installer.ts InstallerSpec.
type InstallerSpec struct {
	// Name is shown in the log: "Herdr Core", "Claude Code".
	Name string
	// Script is the official installer's URL.
	Script string
	// Shell is sh, bash or ps1.
	Shell string
	// Env is the run's environment (KEY=VALUE); nil is this process's.
	Env []string
	// Timeout defaults to 10 minutes.
	Timeout time.Duration
	// Watch: folders the download lands in besides the run's temp folder.
	Watch []string
	// Size is the download's size in bytes, when the release says (ok false when it doesn't).
	Size func(ctx context.Context) (int64, bool)
	// Dir is where the script runs; empty is the user's home folder.
	Dir string
}

// InstallerProgress is installer.ts InstallerProgress: Step is download
// or install; Progress (0..1) is nil while the size isn't known.
type InstallerProgress struct {
	Step     string
	Progress *float64
}

// Installer is installer.ts Installer: the run's log, or an error (an
// *InstallError from RunInstaller).
type Installer func(ctx context.Context, spec InstallerSpec, onProgress func(InstallerProgress)) (string, error)

const (
	installLogLines = 300
	installPoll     = 250 * time.Millisecond
	// installSizeTimeout bounds asking the release for the download's size.
	installSizeTimeout = 10 * time.Second
)

var ansiRe = lazyre.New(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07]*(\x07|\x1b\\)|\r`)

// LogTail is installer.ts LogTail: the run's output, its last lines,
// without colours.
type LogTail struct {
	mu      sync.Mutex
	max     int
	lines   []string
	partial map[string]string
	order   []string
}

// NewLogTail keeps the last max lines (installer.ts LOG_LINES when max <= 0).
func NewLogTail(max int) *LogTail {
	if max <= 0 {
		max = installLogLines
	}
	return &LogTail{max: max, partial: map[string]string{}}
}

// Push adds a whole line.
func (t *LogTail) Push(line string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.push(line)
}

func (t *LogTail) push(line string) {
	t.lines = append(t.lines, line)
	if len(t.lines) > t.max {
		t.lines = append([]string(nil), t.lines[len(t.lines)-t.max:]...)
	}
}

// Write takes a chunk of a stream's output; whole lines are kept as they end.
func (t *LogTail) Write(stream, chunk string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	prev, seen := t.partial[stream]
	if !seen {
		t.order = append(t.order, stream)
	}
	parts := strings.Split(prev+ansiRe.ReplaceAllString(chunk, ""), "\n")
	t.partial[stream] = parts[len(parts)-1]
	for _, l := range parts[:len(parts)-1] {
		if strings.TrimSpace(l) != "" {
			t.push(strings.TrimRightFunc(l, unicode.IsSpace))
		}
	}
}

// Text is the lines kept, then each stream's unfinished line.
func (t *LogTail) Text() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := append([]string(nil), t.lines...)
	for _, s := range t.order {
		if l := t.partial[s]; strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

var (
	ruleLineRe = lazyre.New(`^[-=*#.\s]+$`)
	failLineRe = lazyre.New(`(?i)error|fail|cannot|can't|unable|denied|not |no build|needs|damaged|mismatch|unsupported|refused|timed out`)
)

// LastMeaningfulLine is installer.ts lastMeaningfulLine: the last line
// that says something went wrong, else the last line.
func LastMeaningfulLine(log string) string {
	var lines []string
	for _, l := range strings.Split(log, "\n") {
		l = strings.TrimSpace(l)
		if l != "" && !strings.HasPrefix(l, "$ ") && !ruleLineRe.MatchString(l) {
			lines = append(lines, l)
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if failLineRe.MatchString(lines[i]) {
			return lines[i]
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return lines[len(lines)-1]
}

var failureKinds = []struct {
	code string
	re   *lazyre.Regexp
}{
	{"region", lazyre.New(`(?i)supported-countries|not available in your (country|region)|unsupported (country|region)`)},
	{"disk", lazyre.New(`(?i)no space left|ENOSPC|disk (is )?full`)},
	{"checksum", lazyre.New(`(?i)checksum|damaged|sha-?256 mismatch`)},
	{"unsupported", lazyre.New(`(?i)no build for|not supported|unsupported (operating system|architecture|platform)|runs on Linux and macOS`)},
	{"network", lazyre.New(`(?i)could not resolve|couldn't resolve|failed to connect|connection (refused|reset|timed out)|cannot reach|download failed|ENOTFOUND|ECONNRESET|ECONNREFUSED|ETIMEDOUT|EAI_AGAIN|ENETUNREACH|SSL|certificate|fetch failed|network|proxy|Operation timed out|HTTP (4|5)\d\d|returned error: (4|5)\d\d`)},
	{"permission", lazyre.New(`(?i)permission denied|EACCES|EPERM|operation not permitted|read-only file system`)},
	{"needs", lazyre.New(`(?i)needs (curl|tar|bash|unzip)|command not found|neither is installed|is required`)},
}

// ClassifyFailure is installer.ts classifyFailure.
func ClassifyFailure(log string) string {
	for _, k := range failureKinds {
		if k.re.MatchString(log) {
			return k.code
		}
	}
	return "failed"
}

// LargestNewFile is installer.ts largestNewFile: the largest file under
// dir (depth levels deep) changed since `since`, in bytes.
func LargestNewFile(dir string, since time.Time, depth int) int64 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var best int64
	// A file's mtime may be the server's (curl -R) or a second behind.
	floor := since.Add(-2 * time.Second)
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if e.IsDir() {
			if depth > 0 {
				best = max(best, LargestNewFile(p, since, depth-1))
			}
			continue
		}
		if e.Type()&fs.ModeType != 0 {
			continue
		}
		st, err := os.Stat(p)
		if err != nil {
			continue // gone already
		}
		if !st.ModTime().Before(floor) || !fileCtime(st).Before(floor) {
			best = max(best, st.Size())
		}
	}
	return best
}

// fetchHost is new URL(u).host.
func fetchHost(u string) string {
	if p, err := url.Parse(u); err == nil {
		return p.Host
	}
	return u
}

// netWhy is Node's fetch failure cause: its code when it has one.
func netWhy(err error) string {
	var dns *net.DNSError
	if errors.As(err, &dns) {
		if dns.IsTimeout || dns.IsTemporary {
			return "EAI_AGAIN"
		}
		return "ENOTFOUND"
	}
	for _, c := range []struct {
		errno syscall.Errno
		code  string
	}{
		{syscall.ECONNREFUSED, "ECONNREFUSED"},
		{syscall.ECONNRESET, "ECONNRESET"},
		{syscall.ETIMEDOUT, "ETIMEDOUT"},
		{syscall.ENETUNREACH, "ENETUNREACH"},
	} {
		if errors.Is(err, c.errno) {
			return c.code
		}
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err.Error()
	}
	return err.Error()
}

var installHTTP = &http.Client{}

// InstallProxy is the proxy for an installer's URL, "" to go direct (the
// server sets it: Settings → Network's proxy, else the environment's, else
// the system's). Go's client and the script's curl read only the
// environment, which an Alma started from Finder doesn't have, so where
// chatgpt.com or GitHub is reached through a proxy set as the system's the
// install went direct and timed out (Discord: JoeyBase).
var InstallProxy func(ctx context.Context, target string) string

func installProxy(ctx context.Context, target string) string {
	if InstallProxy == nil {
		return ""
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return InstallProxy(pctx, target)
}

var installClients sync.Map // proxy URI → *http.Client

// installClient is the client for target: through its proxy, if it has one.
func installClient(ctx context.Context, target string) *http.Client {
	p := installProxy(ctx, target)
	if p == "" {
		return installHTTP
	}
	u, err := url.Parse(p)
	if err != nil || u.Host == "" {
		return installHTTP
	}
	if c, ok := installClients.Load(p); ok {
		return c.(*http.Client)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyURL(u)
	c := &http.Client{Transport: tr}
	installClients.Store(p, c)
	return c
}

var proxyEnvKeys = []string{"https_proxy", "HTTPS_PROXY", "http_proxy", "HTTP_PROXY", "all_proxy", "ALL_PROXY"}

// withProxyEnv hands the script proxy in the variables curl and the
// installers read, unless its environment names a proxy of its own. A
// SOCKS proxy becomes socks5h: the proxy looks names up, as the local
// resolver may answer with a poisoned address.
func withProxyEnv(env []string, proxy string) []string {
	if proxy == "" {
		return env
	}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if v != "" && slices.Contains(proxyEnvKeys, k) {
			return env
		}
	}
	if rest, ok := strings.CutPrefix(proxy, "socks5://"); ok {
		proxy = "socks5h://" + rest
	}
	for _, k := range proxyEnvKeys {
		env = envWith(env, k, proxy)
	}
	has := false
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if v != "" && (k == "no_proxy" || k == "NO_PROXY") {
			has = true
		}
	}
	if !has {
		env = envWith(env, "no_proxy", "localhost,127.0.0.1,::1")
		env = envWith(env, "NO_PROXY", "localhost,127.0.0.1,::1")
	}
	return env
}

// proxyShown is the proxy for the log, without its credentials.
func proxyShown(proxy string) string {
	u, err := url.Parse(proxy)
	if err != nil {
		return "set"
	}
	u.User = nil
	return u.String()
}

func fetchText(ctx context.Context, u string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	host := fetchHost(u)
	body, err := func() ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		res, err := installClient(ctx, u).Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		if res.StatusCode < 200 || res.StatusCode > 299 {
			return nil, fmt.Errorf("%s answered HTTP %d", host, res.StatusCode)
		}
		return io.ReadAll(res.Body)
	}()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", fmt.Errorf("cannot reach %s: timed out", host)
		}
		return "", fmt.Errorf("cannot reach %s: %s", host, netWhy(err))
	}
	return string(body), nil
}

// FetchJSON is installer.ts fetchJson: a JSON document, or nil on any trouble.
func FetchJSON(ctx context.Context, u string, timeout time.Duration) any {
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	s, err := fetchText(ctx, u, timeout)
	if err != nil {
		return nil
	}
	var v any
	if json.Unmarshal([]byte(s), &v) != nil {
		return nil
	}
	return v
}

// ContentLength is installer.ts contentLength: a download's
// Content-Length, ok false when there is none.
func ContentLength(ctx context.Context, u string, timeout time.Duration) (int64, bool) {
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
	if err != nil {
		return 0, false
	}
	res, err := installClient(ctx, u).Do(req)
	if err != nil {
		return 0, false
	}
	res.Body.Close()
	n, err := strconv.ParseFloat(strings.TrimSpace(res.Header.Get("Content-Length")), 64)
	if err != nil || res.StatusCode < 200 || res.StatusCode > 299 || math.IsInf(n, 0) || n <= 0 {
		return 0, false
	}
	return int64(n), true
}

var htmlPageRe = lazyre.New(`(?i)^\s*<(!doctype|html)`)

// envWith is env with key set (replacing every key of that name).
func envWith(env []string, key, val string) []string {
	return append(envWithout(env, key), key+"="+val)
}

func envWithout(env []string, key string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if k != key {
			out = append(out, kv)
		}
	}
	return out
}

// RunInstaller is installer.ts runInstaller.
func RunInstaller(ctx context.Context, spec InstallerSpec, onProgress func(InstallerProgress)) (string, error) {
	log := NewLogTail(0)
	win := spec.Shell == "ps1"
	if win {
		log.Push("$ irm " + spec.Script + " | iex")
	} else {
		log.Push("$ curl -fsSL " + spec.Script + " | " + spec.Shell)
	}
	log.Push("# " + osType() + " " + osRelease() + " " + nodeArch(runtime.GOARCH))
	proxy := installProxy(ctx, spec.Script)
	if proxy != "" {
		log.Push("# proxy " + proxyShown(proxy))
	}
	onProgress(InstallerProgress{Step: "download"})
	fail := func(message, code string) (string, error) {
		log.Push(message)
		text := log.Text()
		if code == "" {
			code = ClassifyFailure(text)
		}
		return "", &InstallError{Message: message, Code: code, Log: text}
	}
	stage, err := os.MkdirTemp("", "alma-install-")
	if err != nil {
		return fail("could not make a folder for the installer: "+err.Error(), "")
	}
	defer func() { go os.RemoveAll(stage) }()
	tmp := filepath.Join(stage, "tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return fail("could not make a folder for the installer: "+err.Error(), "")
	}

	script, err := fetchText(ctx, spec.Script, 60*time.Second)
	if err != nil {
		return fail(err.Error(), "network")
	}
	if htmlPageRe.MatchString(script) {
		return fail(fetchHost(spec.Script)+" sent a web page instead of the installer (a proxy or a captive portal?)", "network")
	}
	name := "install.sh"
	if win {
		name = "install.ps1"
	}
	file := filepath.Join(stage, name)
	if err := os.WriteFile(file, []byte(script), 0o700); err != nil {
		return fail("could not save the installer: "+err.Error(), "")
	}
	var size int64
	if spec.Size != nil {
		sctx, cancel := context.WithTimeout(ctx, installSizeTimeout)
		got := make(chan int64, 1)
		go func() {
			n, ok := spec.Size(sctx)
			if !ok {
				n = 0
			}
			got <- n
		}()
		select {
		case size = <-got:
		case <-sctx.Done():
		}
		cancel()
	}

	env := spec.Env
	if env == nil {
		env = os.Environ()
	}
	env = envWith(env, "TMPDIR", tmp)
	env = envWith(env, "TMP", tmp)
	env = envWith(env, "TEMP", tmp)
	// Nothing to answer: the scripts ask only when there is a terminal.
	env = envWithout(env, "TERM_PROGRAM")
	env = envWith(env, "TERM", "dumb")
	env = envWith(env, "NONINTERACTIVE", "1")
	env = withProxyEnv(env, proxy)
	var cmd *exec.Cmd
	switch {
	case win:
		cmd = exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", file)
	case spec.Shell == "bash":
		cmd = exec.Command("bash", file)
	default:
		cmd = exec.Command("/bin/sh", file)
	}
	cmd.Env = env
	cmd.Dir = spec.Dir
	if cmd.Dir == "" {
		cmd.Dir, _ = os.UserHomeDir()
	}
	// Its own session: no terminal to take over or to ask on.
	installerProcAttr(cmd)
	started := time.Now()
	watch := append([]string{tmp}, spec.Watch...)
	var best int64
	sent := -1
	tick := func() {
		for _, d := range watch {
			best = max(best, LargestNewFile(d, started, 3))
		}
		if size <= 0 {
			return
		}
		p := math.Min(float64(best)/float64(size), 1)
		// Whole percents only: the state goes to every client.
		pct := int(math.Floor(p * 100))
		if pct == sent {
			return
		}
		sent = pct
		if p >= 0.999 {
			one := 1.0
			onProgress(InstallerProgress{Step: "install", Progress: &one})
		} else {
			onProgress(InstallerProgress{Step: "download", Progress: &p})
		}
	}
	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}

	stdout, err := cmd.StdoutPipe()
	if err == nil {
		var stderr io.ReadCloser
		if stderr, err = cmd.StderrPipe(); err == nil {
			err = cmd.Start()
			if err == nil {
				var wg sync.WaitGroup
				for _, s := range []struct {
					name string
					r    io.Reader
				}{{"out", stdout}, {"err", stderr}} {
					wg.Add(1)
					go func() {
						defer wg.Done()
						buf := make([]byte, 32*1024)
						for {
							n, rerr := s.r.Read(buf)
							if n > 0 {
								log.Write(s.name, string(buf[:n]))
							}
							if rerr != nil {
								return
							}
						}
					}()
				}
				done := make(chan error, 1)
				go func() {
					wg.Wait()
					done <- cmd.Wait()
				}()
				timedOut := false
				poll := time.NewTicker(installPoll)
				kill := time.NewTimer(timeout)
				var werr error
			wait:
				for {
					select {
					case werr = <-done:
						break wait
					case <-poll.C:
						tick()
					case <-kill.C:
						timedOut = true
						killInstaller(cmd)
					case <-ctx.Done():
						killInstaller(cmd)
					}
				}
				poll.Stop()
				kill.Stop()
				tick()
				if timedOut {
					return fail(fmt.Sprintf("the %s installer took longer than %d minutes", spec.Name, int(jsRound(float64(timeout)/float64(time.Minute)))), "timeout")
				}
				if werr != nil {
					code := "null"
					var ee *exec.ExitError
					if errors.As(werr, &ee) {
						if c := ee.ExitCode(); c >= 0 {
							code = strconv.Itoa(c)
						}
					} else {
						return fail("could not run the installer: "+werr.Error(), "needs")
					}
					why := LastMeaningfulLine(log.Text())
					if why == "" {
						why = fmt.Sprintf("the %s installer stopped (exit %s)", spec.Name, code)
					}
					return fail(strings.TrimPrefix(why, "hc: "), "")
				}
				var last *float64
				if size > 0 {
					one := 1.0
					last = &one
				}
				onProgress(InstallerProgress{Step: "install", Progress: last})
				return log.Text(), nil
			}
		}
	}
	return fail("could not run the installer: "+err.Error(), "needs")
}

// osType is Node's os.type().
func osType() string {
	switch runtime.GOOS {
	case "darwin":
		return "Darwin"
	case "linux":
		return "Linux"
	case "windows":
		return "Windows_NT"
	}
	return runtime.GOOS
}

// nodeArch is Node's process.arch for a GOARCH.
func nodeArch(goarch string) string {
	switch goarch {
	case "amd64":
		return "x64"
	case "386":
		return "ia32"
	}
	return goarch
}

// nodePlatform is Node's process.platform for a GOOS.
func nodePlatform(goos string) string {
	if goos == "windows" {
		return "win32"
	}
	return goos
}
