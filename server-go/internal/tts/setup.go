package tts

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// setupState is Node's ttsSetupState. Go runs the setup, so it owns it.
type setupState struct {
	active                   bool
	proc                     *setupProc // the model download, once spawned
	startedAt                time.Time
	downloaded, total, speed any
	message, err             any
}

type setupProc struct{ exited bool }

// setupTimeout is when GET /local-status takes a setup for dead.
const setupTimeout = 30 * time.Minute

// --- GET /api/tts/local-status ----------------------------------------------

var reLocalWeights = lazyre.New(`\.(safetensors|npz|bin)$`)

// findWeights is local-status's: a weight file anywhere under dir
// (directories only, not links, and not dot-directories).
func findWeights(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Type().IsRegular() && reLocalWeights.MatchString(e.Name()) {
			return true
		}
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && findWeights(filepath.Join(dir, e.Name())) {
			return true
		}
	}
	return false
}

func (s *Service) localStatus(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	p, ok := s.setupPaths(r.Context())
	if !ok {
		return httpx.ErrDefer
	}
	ttsDir := s.ttsRoot()
	hasPython := s.findOnPath(s.pythonCmd()) != ""
	hasUv := s.resolveUvPath(p) != ""
	apple := s.appleSilicon()
	// Node checks bin/python3 here on every platform.
	hasVenv := exists(filepath.Join(ttsDir, ".venv", "bin", "python3"))
	hasDeps := hasVenv && exists(filepath.Join(ttsDir, ".venv", ".deps-installed"))
	hasModel := false
	if md := filepath.Join(ttsDir, "models", "CustomVoice-1.7B"); exists(md) {
		hasModel = findWeights(md)
	}
	hasScript := exists(filepath.Join(ttsDir, "tts_cli.py"))

	s.mu.Lock()
	st := &s.setup
	if st.active {
		procDead := st.proc != nil && st.proc.exited
		if procDead || time.Since(st.startedAt) > setupTimeout {
			msg := "Setup timed out"
			if procDead {
				msg = "Setup process crashed"
			}
			*st = setupState{err: msg}
		}
	}
	var progress any
	var message any = ""
	if st.active {
		pr := jsonx.NewObject()
		pr.Set("downloaded", st.downloaded)
		pr.Set("total", st.total)
		pr.Set("speed", st.speed)
		progress = pr
		message = st.message
	}
	active, setupErr := st.active, st.err
	if setupErr == nil {
		setupErr = ""
	}
	s.mu.Unlock()

	o := jsonx.NewObject()
	o.Set("available", apple && (hasPython || hasUv))
	o.Set("ready", apple && (hasPython || hasUv) && hasVenv && hasDeps && hasModel && hasScript)
	o.Set("hasPython", hasPython)
	o.Set("hasUv", hasUv)
	o.Set("isAppleSilicon", apple)
	o.Set("hasVenv", hasVenv)
	o.Set("hasDeps", hasDeps)
	o.Set("hasModel", hasModel)
	o.Set("hasScript", hasScript)
	o.Set("isSettingUp", active)
	o.Set("setupProgress", progress)
	o.Set("setupMessage", message)
	o.Set("setupError", setupErr)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// --- POST /api/tts/setup ----------------------------------------------------

// proxyEnv is the process env with Settings → Network's proxy for
// HuggingFace and pip (server.ts builds it twice, the same way).
func (s *Service) proxyEnv(settings *jsonx.Object) []string {
	env := os.Environ()
	var proxy any
	if settings != nil {
		proxy = field(settings.Val("network"), "proxy")
	}
	if jsonx.Truthy(field(proxy, "enabled")) && jsonx.Truthy(field(proxy, "host")) && jsonx.Truthy(field(proxy, "port")) {
		auth := ""
		if u := field(proxy, "username"); jsonx.Truthy(u) {
			auth = jsonx.ToString(u) + ":" + jsonx.ToString(or(field(proxy, "password"), "")) + "@"
		}
		scheme := "socks5"
		if t := field(proxy, "type"); t != "socks5" {
			scheme = jsonx.ToString(or(t, "http"))
		}
		u := scheme + "://" + auth + jsonx.ToString(field(proxy, "host")) + ":" + jsonx.ToString(field(proxy, "port"))
		env = setEnv(env, "HTTP_PROXY", u)
		env = setEnv(env, "HTTPS_PROXY", u)
		env = setEnv(env, "http_proxy", u)
		env = setEnv(env, "https_proxy", u)
	}
	return env
}

func setEnv(env []string, k, v string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, k+"=") {
			out = append(out, kv)
		}
	}
	return append(out, k+"="+v)
}

// proxySettingsPlain reports a proxy whose fields this port turns into the
// same URL Node does (strings and finite numbers).
func proxySettingsPlain(settings *jsonx.Object) bool {
	if settings == nil {
		return true
	}
	proxy := field(settings.Val("network"), "proxy")
	for _, k := range []string{"enabled", "host", "port", "username", "password", "type"} {
		switch field(proxy, k).(type) {
		case nil, string, bool, float64:
		default:
			return false
		}
	}
	return true
}

// execErr is the message of child_process.execFile's error.
func execErr(file string, args []string, stderr []byte, err error) error {
	if isNotFound(err) {
		return errors.New("spawn " + file + " ENOENT")
	}
	cmd := file
	if len(args) > 0 {
		cmd += " " + strings.Join(args, " ")
	}
	return errors.New("Command failed: " + cmd + "\n" + jsonx.DecodeUTF8(stderr))
}

func isNotFound(err error) bool {
	var pe *fs.PathError
	return errors.As(err, &pe) && errors.Is(pe.Err, syscall.ENOENT) || errors.Is(err, exec.ErrNotFound)
}

// execFile is promisify(execFile)(file, args, {timeout, env}).
func execFile(ctx context.Context, timeout time.Duration, env []string, file string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, file, args...)
	cmd.Env = env
	prepCmd(cmd, true)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return execErr(file, args, stderr.Bytes(), err)
	}
	return nil
}

// nodeFsErr is the message of a failed fs call in Node ("EACCES: permission
// denied, mkdir '/x'").
func nodeFsErr(syscallName, path string, err error) error {
	var code, desc string
	switch {
	case errors.Is(err, fs.ErrNotExist):
		code, desc = "ENOENT", "no such file or directory"
	case errors.Is(err, fs.ErrPermission):
		code, desc = "EACCES", "permission denied"
	case errors.Is(err, syscall.ENOTDIR):
		code, desc = "ENOTDIR", "not a directory"
	case errors.Is(err, syscall.EISDIR):
		code, desc = "EISDIR", "illegal operation on a directory"
	case errors.Is(err, fs.ErrExist):
		code, desc = "EEXIST", "file already exists"
	default:
		return err
	}
	return errors.New(code + ": " + desc + ", " + syscallName + " '" + path + "'")
}

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return nodeFsErr("copyfile", src+"' -> '"+dst, err)
	}
	if err := os.WriteFile(dst, b, 0o644); err != nil {
		return nodeFsErr("copyfile", src+"' -> '"+dst, err)
	}
	return nil
}

// setupRun is one POST /api/tts/setup: its SSE stream and the state it
// mirrors into.
type setupRun struct {
	s  *Service
	w  http.ResponseWriter
	rc *http.ResponseController
}

// send is sendEvent: write the event, mirror it into the setup state.
func (u *setupRun) send(data any) {
	_, _ = io.WriteString(u.w, "data: "+string(jsonx.Marshal(data))+"\n\n")
	_ = u.rc.Flush()
	u.s.mu.Lock()
	defer u.s.mu.Unlock()
	st := &u.s.setup
	if m := field(data, "message"); jsonx.Truthy(m) {
		st.message = m
	}
	if field(data, "status") == "downloading" {
		if t, ok := field(data, "total").(float64); ok && t > 0 {
			st.downloaded = or(field(data, "downloaded"), 0.0)
			st.total = t
			st.speed = or(field(data, "speed"), 0.0)
		}
	}
	if jsonx.Truthy(field(data, "error")) {
		st.err = or(field(data, "message"), "Setup failed")
	}
}

func event(status, message string, end bool) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("status", status)
	o.Set("message", message)
	if end {
		o.Set("done", true)
		if status == "error" {
			o.Set("error", true)
		}
	}
	return o
}

func (u *setupRun) progress(msg string) { u.send(event("progress", msg, false)) }

func (s *Service) runSetup(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	// What Go cannot read is Node's to answer, so read it before the stream.
	p, ok := s.appPaths(r.Context())
	if !ok {
		return httpx.ErrDefer
	}
	var settings *jsonx.Object
	if s.appleSilicon() {
		st, err := s.Settings(r.Context())
		if err != nil || !proxySettingsPlain(st) {
			return httpx.ErrDefer
		}
		settings = st
	}

	s.mu.Lock()
	if s.setup.active && s.setup.proc != nil && !s.setup.proc.exited {
		s.mu.Unlock()
		o := jsonx.NewObject()
		o.Set("error", "already_running")
		o.Set("message", "TTS setup is already in progress")
		httpx.JSON(w, r, http.StatusConflict, o)
		return nil
	}
	s.setup = setupState{active: true, startedAt: time.Now(), message: "Starting setup...", downloaded: 0.0, total: 0.0, speed: 0.0}
	s.mu.Unlock()

	h := w.Header()
	httpx.Common(h)
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	u := &setupRun{s: s, w: w, rc: http.NewResponseController(w)}
	_ = u.rc.Flush()

	if !s.appleSilicon() {
		// Node leaves the state active here (until local-status times it out).
		u.send(event("error", "Requires Apple Silicon Mac (M1/M2/M3/M4).", true))
		return nil
	}
	// The setup outlives a client that goes away, as Node's does.
	ctx := context.WithoutCancel(r.Context())
	err := s.setupSteps(ctx, u, p, settings)
	if errors.Is(err, errSetupStopped) {
		return nil
	}
	if err != nil {
		u.send(event("error", err.Error(), true))
		s.mu.Lock()
		s.setup = setupState{err: err.Error()}
		s.mu.Unlock()
		return nil
	}
	u.send(event("success", "Setup complete! TTS is ready to use.", true))
	s.mu.Lock()
	s.setup = setupState{err: ""}
	s.mu.Unlock()
	return nil
}

// errSetupStopped is a setup that ended with its own error event and left
// the state as it is (no scripts in the bundle).
var errSetupStopped = errors.New("tts: setup stopped")

func (s *Service) setupSteps(ctx context.Context, u *setupRun, p appPaths, settings *jsonx.Object) error {
	ttsDir := s.ttsRoot()
	modelsDir := filepath.Join(ttsDir, "models")

	u.progress("Creating directories...")
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		return nodeFsErr("mkdir", modelsDir, err)
	}

	u.progress("Copying TTS scripts...")
	copied := false
	for _, dir := range []string{
		filepath.Join(p.resources, "tts"),
		filepath.Join(p.appPath, "electron", "tts"),
		filepath.Join(p.appPath, "..", "electron", "tts"),
	} {
		if !exists(filepath.Join(dir, "tts_cli.py")) {
			continue
		}
		for _, f := range []string{"tts_cli.py", "main.py", "requirements.txt", "download_model.py"} {
			if src := filepath.Join(dir, f); exists(src) {
				if err := copyFile(src, filepath.Join(ttsDir, f)); err != nil {
					return err
				}
			}
		}
		copied = true
		break
	}
	if !copied {
		u.send(event("error", "TTS scripts not found in app bundle.", true))
		return errSetupStopped
	}

	env := setEnv(s.proxyEnv(settings), "HF_HUB_ENABLE_HF_TRANSFER", "0")
	// The bundled uv must not read the user's uv.toml: a setting this uv
	// can't parse (a relative exclude-newer like "0 days") fails the install.
	env = setEnv(env, "UV_NO_CONFIG", "1")

	python, err := s.ensurePython(ctx, ttsDir, p, u.progress, env)
	if err != nil {
		return err
	}
	venvPython, err := s.ensureVenv(ctx, ttsDir, python, p, u.progress, env)
	if err != nil {
		return err
	}

	u.progress("Preparing model download...")
	return s.download(ctx, u, venvPython, filepath.Join(ttsDir, "download_model.py"), modelsDir, env)
}

// ensurePython is tts-python.ts's: an existing Python, else one uv installs.
func (s *Service) ensurePython(ctx context.Context, ttsDir string, p appPaths, progress func(string), env []string) (string, error) {
	if py := s.resolvePythonPath(ttsDir); py != "" {
		return py, nil
	}
	uv := s.resolveUvPath(p)
	if uv == "" {
		return "", errors.New("Python 3 not found and uv is not available to install it. Install Python manually: brew install python3")
	}
	progress("Downloading Python runtime via uv...")
	dir := filepath.Join(ttsDir, "python")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", nodeFsErr("mkdir", dir, err)
	}
	if err := execFile(ctx, 5*time.Minute, env, uv, "python", "install", "3.12", "--python-preference", "only-managed", "--install-dir", dir); err != nil {
		return "", err
	}
	progress("Python runtime installed.")
	py := s.resolvePythonPath(ttsDir)
	if py == "" {
		return "", errors.New("Failed to locate Python after uv installation.")
	}
	return py, nil
}

// ensureVenv is tts-python.ts's: the venv and its dependencies, by uv when
// there is one, else venv and pip; the marker records a finished install.
func (s *Service) ensureVenv(ctx context.Context, ttsDir, python string, p appPaths, progress func(string), env []string) (string, error) {
	binDir, pyBin := s.venvBin()
	venv := filepath.Join(ttsDir, ".venv")
	venvPython := filepath.Join(venv, binDir, pyBin)
	reqs := filepath.Join(ttsDir, "requirements.txt")
	marker := filepath.Join(venv, ".deps-installed")
	venvExists, depsInstalled := exists(venvPython), exists(marker)
	if venvExists && depsInstalled {
		progress("Virtual environment already exists.")
		return venvPython, nil
	}
	if uv := s.resolveUvPath(p); uv != "" {
		if !venvExists {
			progress("Creating Python virtual environment (uv)...")
			if err := execFile(ctx, time.Minute, env, uv, "venv", "--python", python, venv); err != nil {
				return "", err
			}
		}
		progress("Installing dependencies with uv (this is fast)...")
		if err := execFile(ctx, 10*time.Minute, env, uv, "pip", "install", "-r", reqs, "--python", venvPython); err != nil {
			return "", err
		}
	} else {
		if !venvExists {
			progress("Creating Python virtual environment...")
			// Node runs this one with its own env, not the proxy one.
			if err := execFile(ctx, time.Minute, os.Environ(), python, "-m", "venv", venv); err != nil {
				return "", err
			}
		}
		progress("Installing dependencies (this may take a few minutes)...")
		pip := "pip"
		if s.isWin() {
			pip = "pip.exe"
		}
		if err := execFile(ctx, 10*time.Minute, env, filepath.Join(venv, binDir, pip), "install", "-r", reqs); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(marker, []byte(time.Now().UTC().Format("2006-01-02T15:04:05.000Z")), 0o644); err != nil {
		return "", nodeFsErr("open", marker, err)
	}
	return venvPython, nil
}

// download runs download_model.py, forwarding each JSON line it prints.
func (s *Service) download(ctx context.Context, u *setupRun, python, script, modelsDir string, env []string) error {
	cmd := exec.CommandContext(ctx, python, script, modelsDir)
	cmd.Env = env
	prepCmd(cmd, false)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		if isNotFound(err) {
			return errors.New("spawn " + python + " ENOENT")
		}
		return err
	}
	proc := &setupProc{}
	s.mu.Lock()
	s.setup.proc = proc
	s.mu.Unlock()

	br := bufio.NewReader(stdout)
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			break // the line without a newline is dropped, as Node drops it
		}
		text := jsonx.DecodeUTF8(line[:len(line)-1])
		if strings.TrimSpace(text) == "" {
			continue
		}
		if v, err := jsonx.Parse([]byte(text)); err == nil {
			if v == nil {
				// sendEvent(null) writes, then throws reading null.message.
				_, _ = io.WriteString(u.w, "data: null\n\n")
				_ = u.rc.Flush()
				continue
			}
			u.send(v)
		}
	}
	werr := cmd.Wait()
	s.mu.Lock()
	proc.exited = true
	s.mu.Unlock()
	if werr == nil {
		return nil
	}
	if stderr.Len() > 0 {
		return errors.New(jsonx.DecodeUTF8(stderr.Bytes()))
	}
	code := "null"
	var ee *exec.ExitError
	if errors.As(werr, &ee) && ee.ExitCode() >= 0 {
		code = strconv.Itoa(ee.ExitCode())
	}
	return errors.New("Download process exited with code " + code)
}
