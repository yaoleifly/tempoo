// Package feishu serves the /api/feishu/* routes (B95): the Feishu/Lark
// QR-scan connection through the official lark-cli (electron/channels/
// lark-cli-manager.ts's LarkCliManager, one per brand), and the bot's
// sends, file sends and reactions, which run lark-cli's `api` and
// `im +messages-send` the way FeishuBot does. The bots themselves — the
// event consumer and their history — stay in Node (electron/go-b95-bridge.ts);
// Go reads their lark-cli profile from it and hands back the bookkeeping.
package feishu

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// FallbackVersion is FALLBACK_CLI_VERSION.
const FallbackVersion = "1.0.51"

var (
	ansiRE    = lazyre.New("\x1b\\[[0-9;]*[A-Za-z]")
	versionRE = lazyre.New(`(\d+\.\d+\.\d+)`)
)

func stripAnsi(s string) string { return ansiRE.ReplaceAllString(s, "") }

// nodePlatform is process.platform for this build.
func nodePlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// nodeArch is process.arch for this build.
func nodeArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	case "386":
		return "ia32"
	}
	return runtime.GOARCH
}

func exeExt() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// Result is runLarkCli's RunResult.
type Result struct {
	Code           int
	Stdout, Stderr string
}

// CLI finds, installs and runs lark-cli (the module-level half of
// lark-cli-manager.ts, shared by both brands).
type CLI struct {
	// Env answers Node's process.resourcesPath and process.cwd(), the
	// first two places findLarkCli looks (nil: neither).
	Env func(ctx context.Context) (resourcesPath, cwd string, err error)
	// Home is os.homedir() ("" = the user's home).
	Home string
	// RegistryURL is the npm registry's @larksuite/cli/latest.
	RegistryURL string
	// ReleaseURLs are the download mirrors for an archive.
	ReleaseURLs func(version, archive string) []string
	HTTP        *http.Client

	mu         sync.Mutex
	envDone    bool
	resources  string
	cwd        string
	resolved   string
	version    string
	installing chan struct{}
	installed  string
	installErr error
}

func (c *CLI) home() string {
	if c.Home != "" {
		return c.Home
	}
	h, _ := os.UserHomeDir()
	return h
}

// installDir is INSTALL_DIR (~/.config/alma/lark-cli).
func (c *CLI) installDir() string { return filepath.Join(c.home(), ".config", "alma", "lark-cli") }

func (c *CLI) managedBinary() string {
	return filepath.Join(c.installDir(), "bin", "lark-cli"+exeExt())
}

func (c *CLI) env(ctx context.Context) (string, string) {
	c.mu.Lock()
	if c.envDone {
		defer c.mu.Unlock()
		return c.resources, c.cwd
	}
	c.mu.Unlock()
	if c.Env == nil {
		return "", ""
	}
	res, cwd, err := c.Env(ctx)
	if err != nil {
		return os.Getenv("ALMA_RESOURCES_PATH"), ""
	}
	c.mu.Lock()
	c.envDone, c.resources, c.cwd = true, res, cwd
	c.mu.Unlock()
	return res, cwd
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// Find is findLarkCli: bundled with the app, the dev vendor dir, the
// Alma-managed download, PATH, then the common npm prefixes ("" = none).
func (c *CLI) Find(ctx context.Context) string {
	c.mu.Lock()
	r := c.resolved
	c.mu.Unlock()
	if r != "" && exists(r) {
		return r
	}
	ext := exeExt()
	res, cwd := c.env(ctx)
	var cands []string
	if res != "" {
		cands = append(cands, filepath.Join(res, "lark-cli", "lark-cli"+ext))
	}
	if cwd != "" {
		cands = append(cands, filepath.Join(cwd, "vendor", "lark-cli", nodePlatform()+"-"+nodeArch(), "lark-cli"+ext))
	}
	cands = append(cands, c.managedBinary())
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir != "" {
			cands = append(cands, filepath.Join(dir, "lark-cli"+ext))
		}
	}
	cands = append(cands, filepath.Join(c.home(), ".hermes", "node", "bin", "lark-cli"), "/usr/local/bin/lark-cli", "/opt/homebrew/bin/lark-cli")
	for _, p := range cands {
		if isFile(p) {
			c.mu.Lock()
			c.resolved = p
			c.mu.Unlock()
			return p
		}
	}
	return ""
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// ChildEnv is the environment lark-cli runs with (G21a: the event consumer).
func ChildEnv() []string { return childEnv() }

// childEnv drops the variables that make lark-cli refuse `config init`
// inside agent workspaces.
func childEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "OPENCLAW_HOME=") || strings.HasPrefix(kv, "HERMES_HOME=") {
			continue
		}
		env = append(env, kv)
	}
	return env
}

// spawnError is the message Node's ChildProcess 'error' event carries for
// a failed spawn.
func spawnError(cli string, err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "spawn " + cli + " ENOENT"
	case errors.Is(err, fs.ErrPermission):
		return "spawn " + cli + " EACCES"
	}
	return err.Error()
}

// lockedBuf collects a child's output while it runs.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return jsonx.DecodeUTF8(l.b.Bytes())
}

// ErrNotInstalled is runLarkCli's 'lark-cli not installed'.
var ErrNotInstalled = errors.New("lark-cli not installed")

// Run is runLarkCli: lark-cli args (no profile), the output captured. A
// timeout kills the child and answers code -1 with "[timeout]" on stderr;
// a failed spawn answers -1 with the spawn error.
func (c *CLI) Run(ctx context.Context, args []string, timeout time.Duration, cwd string, stdin *string) (Result, error) {
	cli := c.Find(ctx)
	if cli == "" {
		return Result{}, ErrNotInstalled
	}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	cmd := exec.Command(cli, args...)
	cmd.Dir = cwd
	cmd.Env = childEnv()
	in := ""
	if stdin != nil {
		in = *stdin
	}
	cmd.Stdin = strings.NewReader(in)
	var out, errb lockedBuf
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Start(); err != nil {
		return Result{Code: -1, Stderr: "\n" + spawnError(cli, err)}, nil
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-done:
		return Result{Code: cmd.ProcessState.ExitCode(), Stdout: out.String(), Stderr: errb.String()}, nil
	case <-t.C:
		_ = cmd.Process.Kill()
		return Result{Code: -1, Stdout: out.String(), Stderr: errb.String() + "\n[timeout]"}, nil
	}
}

// ParseJSON is parseLarkCliJson: the output as JSON, else the JSON from
// its first brace or bracket on (nil when neither parses).
func ParseJSON(output string) any {
	text := jsonx.TrimJS(stripAnsi(output))
	if v, err := jsonx.Parse([]byte(text)); err == nil {
		return v
	}
	start := -1
	for _, i := range []int{strings.IndexByte(text, '{'), strings.IndexByte(text, '[')} {
		if i >= 0 && (start < 0 || i < start) {
			start = i
		}
	}
	if start >= 0 {
		if v, err := jsonx.Parse([]byte(text[start:])); err == nil {
			return v
		}
	}
	return nil
}

// orOutput is `a || b` for two outputs.
func orOutput(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Version is getLarkCliVersion ("" = null): cached once known.
func (c *CLI) Version(ctx context.Context) string {
	c.mu.Lock()
	v := c.version
	c.mu.Unlock()
	if v != "" {
		return v
	}
	if c.Find(ctx) == "" {
		return ""
	}
	res, err := c.Run(ctx, []string{"--version"}, 10*time.Second, "", nil)
	if err != nil {
		return ""
	}
	m := versionRE.FindStringSubmatch(stripAnsi(res.Stdout))
	if m == nil {
		return ""
	}
	c.mu.Lock()
	c.version = m[1]
	c.mu.Unlock()
	return m[1]
}

// EnsureInstalled is ensureLarkCliInstalled: the found binary, else one
// download shared by concurrent callers.
func (c *CLI) EnsureInstalled(ctx context.Context) (string, error) {
	if p := c.Find(ctx); p != "" {
		return p, nil
	}
	c.mu.Lock()
	if ch := c.installing; ch != nil {
		c.mu.Unlock()
		<-ch
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.installed, c.installErr
	}
	ch := make(chan struct{})
	c.installing = ch
	c.mu.Unlock()
	p, err := c.install(ctx)
	c.mu.Lock()
	c.installed, c.installErr, c.installing = p, err, nil
	c.mu.Unlock()
	close(ch)
	return p, err
}

func (c *CLI) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

// latestVersion is resolveLatestVersion.
func (c *CLI) latestVersion(ctx context.Context) string {
	u := c.RegistryURL
	if u == "" {
		u = "https://registry.npmjs.org/@larksuite/cli/latest"
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return FallbackVersion
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return FallbackVersion
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return FallbackVersion
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return FallbackVersion
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return FallbackVersion
	}
	if o, ok := jsonx.AsObject(v); ok {
		if s, ok := o.Val("version").(string); ok {
			if i := strings.IndexByte(s, '-'); i >= 0 {
				s = s[:i]
			}
			return s
		}
	}
	return FallbackVersion
}

func (c *CLI) releaseURLs(version, archive string) []string {
	if c.ReleaseURLs != nil {
		return c.ReleaseURLs(version, archive)
	}
	return []string{
		"https://github.com/larksuite/cli/releases/download/v" + version + "/" + archive,
		"https://registry.npmmirror.com/-/binary/lark-cli/v" + version + "/" + archive,
	}
}

// fetchError is the message Node's fetch rejects with.
func fetchError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return errors.New("This operation was aborted")
	}
	return errors.New("fetch failed")
}

func (c *CLI) download(ctx context.Context, url, dest string) error {
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fetchError(ctx, err)
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return fetchError(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return fetchError(ctx, err)
	}
	return os.WriteFile(dest, data, 0o666)
}

// install is installBinary: the release archive from GitHub (then the
// npmmirror mirror), extracted with tar into the managed bin dir.
func (c *CLI) install(ctx context.Context) (string, error) {
	platform := map[string]string{"darwin": "darwin", "linux": "linux", "win32": "windows"}[nodePlatform()]
	arch := map[string]string{"x64": "amd64", "arm64": "arm64"}[nodeArch()]
	if platform == "" || arch == "" {
		return "", fmt.Errorf("Unsupported platform for lark-cli: %s/%s", nodePlatform(), nodeArch())
	}
	version := c.latestVersion(ctx)
	ext := ".tar.gz"
	if nodePlatform() == "win32" {
		ext = ".zip"
	}
	archive := "lark-cli-" + version + "-" + platform + "-" + arch + ext
	binDir := filepath.Join(c.installDir(), "bin")
	if err := os.MkdirAll(binDir, 0o777); err != nil {
		return "", err
	}
	archivePath := filepath.Join(c.installDir(), archive)
	var lastErr error
	for _, u := range c.releaseURLs(version, archive) {
		if lastErr = c.download(ctx, u, archivePath); lastErr == nil {
			break
		}
	}
	if lastErr != nil {
		return "", fmt.Errorf("Failed to download lark-cli: %s", lastErr.Error())
	}
	tar := exec.Command("tar", "-xf", archivePath, "-C", binDir)
	if err := tar.Start(); err != nil {
		return "", errors.New(spawnError("tar", err))
	}
	if err := tar.Wait(); err != nil {
		code := "null"
		if tar.ProcessState != nil && tar.ProcessState.ExitCode() >= 0 {
			code = fmt.Sprint(tar.ProcessState.ExitCode())
		}
		return "", fmt.Errorf("tar exited with %s", code)
	}
	_ = os.Remove(archivePath)
	name := "lark-cli" + exeExt()
	bin := filepath.Join(binDir, name)
	if !exists(bin) {
		bin = findFile(binDir, name, 2)
		if bin == "" {
			return "", errors.New("lark-cli binary not found in extracted archive")
		}
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(bin, 0o755); err != nil {
			return "", err
		}
	}
	c.mu.Lock()
	c.resolved, c.version = bin, version
	c.mu.Unlock()
	return bin, nil
}

// findFile is findFileRecursive.
func findFile(dir, name string, depth int) string {
	if depth < 0 {
		return ""
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if e.Type().IsRegular() && e.Name() == name {
			return p
		}
		if e.IsDir() {
			if f := findFile(p, name, depth-1); f != "" {
				return f
			}
		}
	}
	return ""
}
