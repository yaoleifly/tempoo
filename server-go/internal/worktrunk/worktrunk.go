// Package worktrunk serves GET /api/worktrunk/status and POST
// /api/worktrunk/install (B59): electron/worktrunkRuntime.ts detection
// (~/.alma/bin, then PATH, then the usual install paths; `wt --version`)
// and the managed install from the GitHub release. All the state that
// matters is on disk, so Node's own detection (worktree creation with
// worktrunk, still in Node) sees what Go installs.
package worktrunk

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the routes' kill-switch name.
const Group = "worktrunk"

const defaultVersion = "0.14.2"

// releaseBase is where the release assets come from (tests swap it).
var releaseBase = "https://github.com/max-sixty/worktrunk/releases/download/"

// Runtime is WorktrunkRuntimeManager: the install-in-progress flag, the
// last status and the cached binary path.
type Runtime struct {
	// Home and Env are os.UserHomeDir and os.Getenv (tests swap them).
	Home func() string
	Env  func(string) string
	GOOS string // runtime.GOOS
	Arch string // runtime.GOARCH
	HTTP *http.Client

	mu         sync.Mutex
	installing bool
	cached     string
}

// Register adds the two routes.
func Register(r *router.Registry, rt *Runtime) {
	r.Handle(http.MethodGet, "/api/worktrunk/status", Group, false, rt.status)
	r.Handle(http.MethodPost, "/api/worktrunk/install", Group, true, rt.install)
}

func (rt *Runtime) home() string {
	if rt.Home != nil {
		return rt.Home()
	}
	h, _ := os.UserHomeDir()
	return h
}

func (rt *Runtime) env(k string) string {
	if rt.Env != nil {
		return rt.Env(k)
	}
	return os.Getenv(k)
}

func (rt *Runtime) goos() string {
	if rt.GOOS != "" {
		return rt.GOOS
	}
	return runtime.GOOS
}

func (rt *Runtime) arch() string {
	if rt.Arch != "" {
		return rt.Arch
	}
	return runtime.GOARCH
}

func (rt *Runtime) binName() string {
	if rt.goos() == "windows" {
		return "wt.exe"
	}
	return "wt"
}

func (rt *Runtime) binDir() string { return filepath.Join(rt.home(), ".alma", "bin") }

// exists is fs.existsSync (a directory counts).
func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func (rt *Runtime) systemPaths() []string {
	h := rt.home()
	if rt.goos() == "windows" {
		return []string{
			filepath.Join(h, ".cargo", "bin", "wt.exe"),
			filepath.Join(h, ".cargo", "bin", "git-wt.exe"),
			filepath.Join(rt.env("LOCALAPPDATA"), "Microsoft", "WinGet", "Packages", "max-sixty.worktrunk_Microsoft.Winget.Source_8wekyb3d8bbwe", "wt.exe"),
		}
	}
	return []string{filepath.Join(h, ".cargo", "bin", "wt"), "/usr/local/bin/wt", "/opt/homebrew/bin/wt", filepath.Join(h, ".local", "bin", "wt")}
}

func (rt *Runtime) inPath() string {
	names := []string{"wt"}
	sep := ":"
	if rt.goos() == "windows" {
		names, sep = []string{"git-wt.exe", "wt.exe"}, ";"
	}
	for _, dir := range strings.Split(rt.env("PATH"), sep) {
		if dir == "" {
			continue
		}
		for _, n := range names {
			c := filepath.Join(dir, n)
			if !exists(c) {
				continue
			}
			if rt.goos() == "windows" && strings.Contains(strings.ToLower(c), "windowsapps") {
				continue
			}
			return c
		}
	}
	return ""
}

// path is getWorktrunkPath; "" for none. Call with mu held.
func (rt *Runtime) path() string {
	if rt.cached != "" && exists(rt.cached) {
		return rt.cached
	}
	if p := filepath.Join(rt.binDir(), rt.binName()); exists(p) {
		rt.cached = p
		return p
	}
	if p := rt.inPath(); p != "" {
		rt.cached = p
		return p
	}
	for _, p := range rt.systemPaths() {
		if exists(p) {
			rt.cached = p
			return p
		}
	}
	return ""
}

var semver = lazyre.New(`(\d+\.\d+\.\d+)`)

// version is getWorktrunkVersion: "" when it fails (null) or prints
// nothing (`version || undefined`).
func version(ctx context.Context, wt string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, wt, "--version")
	hideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &limited{w: &out, n: 1024 * 1024}
	if err := cmd.Run(); err != nil {
		return ""
	}
	s := jsonx.TrimJS(jsonx.DecodeUTF8(out.Bytes()))
	if m := semver.FindString(s); m != "" {
		return m
	}
	return s
}

// limited fails the write past execFile's maxBuffer (the call then fails).
type limited struct {
	w io.Writer
	n int
}

func (l *limited) Write(p []byte) (int, error) {
	if len(p) > l.n {
		return 0, errors.New("maxBuffer exceeded")
	}
	l.n -= len(p)
	return l.w.Write(p)
}

// answer is the WorktrunkStatus mapping: isInstalled, installing,
// version, path, error (undefined fields left out).
func answer(w http.ResponseWriter, r *http.Request, installed bool, ver, path, errMsg string) {
	o := jsonx.NewObject()
	o.Set("isInstalled", installed)
	o.Set("installing", false)
	if ver != "" {
		o.Set("version", ver)
	}
	if path != "" {
		o.Set("path", path)
	}
	if errMsg != "" {
		o.Set("error", errMsg)
	}
	httpx.JSON(w, r, http.StatusOK, o)
}

func (rt *Runtime) status(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	rt.mu.Lock()
	p := rt.path()
	// detectInstallation overwrites the status, installing included: a
	// status call during an install lets the next install start.
	rt.installing = false
	rt.mu.Unlock()
	if p == "" {
		answer(w, r, false, "", "", "")
		return nil
	}
	answer(w, r, true, version(r.Context(), p), p, "")
	return nil
}

func (rt *Runtime) install(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	// `req.body as {…}` destructured: no body (undefined) throws in Node.
	in, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	ver := defaultVersion
	switch v := in.Val("version").(type) {
	case nil:
	case string:
		if v != "" {
			ver = v
		}
	case float64:
		if v != 0 {
			ver = jsonx.MarshalString(v)
		}
	case bool:
		if v {
			ver = "true"
		}
	default:
		return httpx.ErrDefer // an object would print as [object Object]
	}
	force := jsonx.Truthy(in.Val("forceReinstall"))

	rt.mu.Lock()
	if rt.installing {
		rt.mu.Unlock()
		httpx.Error(w, r, http.StatusInternalServerError, "Worktrunk installation is already in progress")
		return nil
	}
	if !force {
		if p := rt.path(); p != "" {
			rt.mu.Unlock()
			answer(w, r, true, version(r.Context(), p), p, "")
			return nil
		}
	}
	rt.installing = true
	rt.mu.Unlock()

	ctx := context.WithoutCancel(r.Context())
	p, err := rt.download(ctx, ver)
	rt.mu.Lock()
	rt.installing = false
	rt.mu.Unlock()
	if err != nil {
		answer(w, r, false, "", "", err.Error())
		return nil
	}
	answer(w, r, true, version(ctx, p), p, "")
	return nil
}

func (rt *Runtime) assetName() (string, error) {
	arm := rt.arch() == "arm64"
	switch rt.goos() {
	case "darwin":
		if arm {
			return "wt-aarch64-apple-darwin.tar.gz", nil
		}
		return "wt-x86_64-apple-darwin.tar.gz", nil
	case "linux":
		if arm {
			return "wt-aarch64-unknown-linux-gnu.tar.gz", nil
		}
		return "wt-x86_64-unknown-linux-gnu.tar.gz", nil
	case "windows":
		return "wt-x86_64-pc-windows-msvc.zip", nil
	}
	return "", fmt.Errorf("Unsupported platform: %s-%s", nodePlatform(rt.goos()), nodeArch(rt.arch()))
}

func nodePlatform(goos string) string {
	if goos == "windows" {
		return "win32"
	}
	return goos
}

func nodeArch(a string) string {
	switch a {
	case "amd64":
		return "x64"
	case "386":
		return "ia32"
	}
	return a
}

// download is the try block of installWorktrunk after the status update.
func (rt *Runtime) download(ctx context.Context, ver string) (string, error) {
	asset, err := rt.assetName()
	if err != nil {
		return "", err
	}
	bin := rt.binDir()
	if err := os.MkdirAll(bin, 0o777); err != nil {
		return "", nodeFSError(err, "mkdir", bin)
	}
	buf, err := rt.fetch(ctx, releaseBase+"v"+ver+"/"+asset)
	if err != nil {
		return "", err
	}
	name := rt.binName()
	var p string
	if strings.HasSuffix(asset, ".tar.gz") {
		p, err = extractTarGz(buf, bin, name)
	} else {
		p, err = extractZip(buf, bin, name)
	}
	if err != nil {
		return "", err
	}
	if rt.goos() != "windows" {
		if err := os.Chmod(p, 0o755); err != nil {
			return "", nodeFSError(err, "chmod", p)
		}
	}
	rt.mu.Lock()
	rt.cached = ""
	found := rt.path()
	rt.mu.Unlock()
	if found == "" {
		return "", errors.New("Installation completed but Worktrunk binary not found")
	}
	return found, nil
}

// fetch is downloadFile: https.get with Alma-App, 301/302 followed (5 at
// most), anything but 200 a failure.
func (rt *Runtime) fetch(ctx context.Context, u string) ([]byte, error) {
	client := rt.HTTP
	if client == nil {
		// https.get takes no proxy from the environment.
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.Proxy = nil
		client = &http.Client{Transport: tr}
	}
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for hops := 0; ; hops++ {
		if hops > 5 {
			return nil, errors.New("Too many redirects")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "Alma-App")
		resp, err := c.Do(req)
		if err != nil {
			return nil, nodeNetError(err)
		}
		if resp.StatusCode == 301 || resp.StatusCode == 302 {
			if loc := resp.Header.Get("Location"); loc != "" {
				resp.Body.Close()
				next, err := url.Parse(loc)
				if err != nil || !next.IsAbs() {
					return nil, errors.New("Invalid URL")
				}
				if next.Scheme != "https" {
					return nil, fmt.Errorf("Protocol \"%s:\" not supported. Expected \"https:\"", next.Scheme)
				}
				u = next.String()
				continue
			}
		}
		if resp.StatusCode != 200 {
			resp.Body.Close()
			return nil, fmt.Errorf("Download failed with status %d", resp.StatusCode)
		}
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, errors.New("aborted")
		}
		return data, nil
	}
}

// nodeNetError words a dial failure as Node's https does.
func nodeNetError(err error) error {
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return fmt.Errorf("getaddrinfo ENOTFOUND %s", dns.Name)
	}
	var op *net.OpError
	if errors.As(err, &op) && errors.Is(err, syscall.ECONNREFUSED) && op.Addr != nil {
		return fmt.Errorf("connect ECONNREFUSED %s", op.Addr.String())
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func nodeFSError(err error, op, p string) error {
	code := "EIO"
	switch {
	case errors.Is(err, os.ErrPermission):
		code = "EACCES"
	case errors.Is(err, os.ErrNotExist):
		code = "ENOENT"
	case errors.Is(err, syscall.ENOTDIR):
		code = "ENOTDIR"
	case errors.Is(err, os.ErrExist):
		code = "EEXIST"
	}
	return fmt.Errorf("%s: %s, %s '%s'", code, nodeFSMessage(code), op, p)
}

func nodeFSMessage(code string) string {
	switch code {
	case "EACCES":
		return "permission denied"
	case "ENOENT":
		return "no such file or directory"
	case "ENOTDIR":
		return "not a directory"
	case "EEXIST":
		return "file already exists"
	}
	return "i/o error"
}

var errNotFound = errors.New("Binary not found in archive")

// extractTarGz extracts the entries named name (or …/name) under dest as
// node-tar's x({filter}) does, then moves a nested one up.
func extractTarGz(buf []byte, dest, name string) (string, error) {
	zr, err := gzip.NewReader(bytes.NewReader(buf))
	if err != nil {
		return "", errors.New("TAR_BAD_ARCHIVE: Unrecognized archive format")
	}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", errors.New("TAR_BAD_ARCHIVE: Unrecognized archive format")
		}
		p := strings.TrimPrefix(h.Name, "./")
		if p != name && !strings.HasSuffix(p, "/"+name) || h.Typeflag != tar.TypeReg {
			continue
		}
		clean := filepath.Clean(filepath.FromSlash(p))
		if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			continue // node-tar strips such paths; never write outside dest
		}
		out := filepath.Join(dest, clean)
		if err := os.MkdirAll(filepath.Dir(out), 0o777); err != nil {
			return "", nodeFSError(err, "mkdir", filepath.Dir(out))
		}
		f, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(h.Mode)&0o777|0o200)
		if err != nil {
			return "", nodeFSError(err, "open", out)
		}
		_, err = io.Copy(f, tr)
		f.Close()
		if err != nil {
			return "", errors.New("TAR_BAD_ARCHIVE: Unrecognized archive format")
		}
	}
	direct := filepath.Join(dest, name)
	if exists(direct) {
		return direct, nil
	}
	entries, _ := os.ReadDir(dest)
	for _, e := range entries {
		sub := filepath.Join(dest, e.Name(), name)
		if exists(sub) {
			if err := os.Rename(sub, direct); err != nil {
				return "", nodeFSError(err, "rename", sub)
			}
			os.RemoveAll(filepath.Join(dest, e.Name()))
			return direct, nil
		}
	}
	return "", errNotFound
}

// extractZip is the Windows asset: the entry named name, else everything.
func extractZip(buf []byte, dest, name string) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(buf), int64(len(buf)))
	if err != nil {
		return "", errors.New("Invalid or unsupported zip format. No END header found")
	}
	write := func(f *zip.File, out string) error {
		rc, err := f.Open()
		if err != nil {
			return err
		}
		defer rc.Close()
		data, err := io.ReadAll(rc)
		if err != nil {
			return err
		}
		return os.WriteFile(out, data, 0o666)
	}
	for _, f := range zr.File {
		n := f.Name
		if n == name || strings.HasSuffix(n, "/"+name) || strings.HasSuffix(n, `\`+name) {
			out := filepath.Join(dest, name)
			if err := write(f, out); err != nil {
				return "", err
			}
			return out, nil
		}
	}
	for _, f := range zr.File {
		clean := filepath.Clean(filepath.FromSlash(strings.ReplaceAll(f.Name, `\`, "/")))
		if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			continue
		}
		out := filepath.Join(dest, clean)
		if f.FileInfo().IsDir() {
			os.MkdirAll(out, 0o777)
			continue
		}
		os.MkdirAll(filepath.Dir(out), 0o777)
		if err := write(f, out); err != nil {
			return "", err
		}
	}
	if direct := filepath.Join(dest, name); exists(direct) {
		return direct, nil
	}
	return "", errNotFound
}
