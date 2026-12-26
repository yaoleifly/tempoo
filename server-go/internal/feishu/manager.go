package feishu

import (
	"context"
	"errors"
	"io"
	"log"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/qrpng"
)

// Phases of a connect flow (ConnectPhase).
const (
	PhaseIdle        = "idle"
	PhaseInstalling  = "installing"
	PhasePendingScan = "pending_scan"
	PhaseFinalizing  = "finalizing"
	PhaseConnected   = "connected"
	PhaseError       = "error"
)

// userLoginDomains is USER_LOGIN_DOMAINS.
const userLoginDomains = "drive,docs,sheets,wiki"

var qrURLRE = lazyre.New(`https?://[^\s'"]+/page/cli\?[^\s'"]+`)

// Manager is LarkCliManager: one brand's lark-cli profile and its QR-scan
// connect flow. The mutex guards the fields; it is never held across a
// lark-cli run, so a state read sees a flow in progress as Node's did.
type Manager struct {
	Brand string
	CLI   *CLI
	// OnConnected runs when a connect flow completes (the server restarts
	// the brand's bot).
	OnConnected func()
	// PollInterval is the user device flow's wait between polls (3s).
	PollInterval time.Duration
	// InitTimeout caps `config init` (10 minutes).
	InitTimeout time.Duration

	mu              sync.Mutex
	phase           string
	verificationURL any
	qrDataURL       any
	scanPurpose     string
	lastError       any
	appInfo         any
	profileName     any
	initProcess     *exec.Cmd
	loginCancelled  bool
}

// NewManager is new LarkCliManager(brand).
func NewManager(brand string, cli *CLI) *Manager {
	return &Manager{Brand: brand, CLI: cli, phase: PhaseIdle, scanPurpose: "app"}
}

func (m *Manager) bg() context.Context { return context.Background() }

// profileArgs scopes a command to the brand's profile.
func (m *Manager) profileArgs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if jsonx.Truthy(m.profileName) {
		return []string{"--profile", jsonx.ToString(m.profileName)}
	}
	return nil
}

// run is LarkCliManager.run.
func (m *Manager) run(args []string, timeout time.Duration, stdin *string) (Result, error) {
	return m.CLI.Run(m.bg(), append(m.profileArgs(), args...), timeout, "", stdin)
}

// isConfigured: a lark-cli profile of this brand exists (preferring
// alma-<brand>, then the active one, then the first).
func (m *Manager) isConfigured() (bool, error) {
	if m.CLI.Find(m.bg()) == "" {
		return false, nil
	}
	res, err := m.CLI.Run(m.bg(), []string{"profile", "list"}, 15*time.Second, "", nil)
	if err != nil {
		return false, err
	}
	list, ok := ParseJSON(orOutput(res.Stdout, res.Stderr)).([]any)
	if !ok {
		return false, nil
	}
	var matches []*jsonx.Object
	for _, p := range list {
		if o, ok := jsonx.AsObject(p); ok && o.Val("brand") == m.Brand {
			matches = append(matches, o)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(matches) == 0 {
		m.profileName = nil
		return false, nil
	}
	var pref *jsonx.Object
	for _, o := range matches {
		if o.Val("name") == "alma-"+m.Brand {
			pref = o
			break
		}
	}
	if pref == nil {
		for _, o := range matches {
			if jsonx.Truthy(o.Val("active")) {
				pref = o
				break
			}
		}
	}
	if pref == nil {
		pref = matches[0]
	}
	switch {
	case jsonx.Truthy(pref.Val("name")):
		m.profileName = pref.Val("name")
	case jsonx.Truthy(pref.Val("appId")):
		m.profileName = pref.Val("appId")
	default:
		m.profileName = nil
	}
	return true, nil
}

// ProfileArgs is profileArgs() (G21a: the Go-owned bot's commands).
func (m *Manager) ProfileArgs() []string { return m.profileArgs() }

// IsConfigured is isConfigured() (G21a: the Go-owned bot's start).
func (m *Manager) IsConfigured() (bool, error) { return m.isConfigured() }

func (m *Manager) configured() bool {
	ok, err := m.isConfigured()
	return err == nil && ok
}

func (m *Manager) refreshAppInfo() {
	var info any
	if res, err := m.run([]string{"config", "show"}, 15*time.Second, nil); err == nil {
		p := ParseJSON(orOutput(res.Stdout, res.Stderr))
		info = p
		if !jsonx.Truthy(p) {
			info = nil
		} else if o, ok := jsonx.AsObject(p); ok && o.Val("ok") == false {
			info = nil
		}
	}
	m.mu.Lock()
	m.appInfo = info
	m.mu.Unlock()
}

// State is getState: when idle or connected it first reflects the
// profiles on disk (connected in an earlier session, or removed since).
func (m *Manager) State() *jsonx.Object {
	m.mu.Lock()
	phase := m.phase
	m.mu.Unlock()
	if phase == PhaseIdle || phase == PhaseConnected {
		if m.configured() {
			m.mu.Lock()
			refresh := m.phase != PhaseConnected || m.appInfo == nil
			m.mu.Unlock()
			if refresh {
				m.refreshAppInfo()
			}
			m.mu.Lock()
			m.phase = PhaseConnected
			m.mu.Unlock()
		} else {
			m.mu.Lock()
			if m.phase == PhaseConnected {
				m.phase = PhaseIdle
				m.appInfo = nil
			}
			m.mu.Unlock()
		}
	}
	m.mu.Lock()
	o := jsonx.NewObject()
	o.Set("phase", m.phase)
	o.Set("brand", m.Brand)
	o.Set("verificationUrl", m.verificationURL)
	o.Set("qrDataUrl", m.qrDataURL)
	o.Set("scanPurpose", m.scanPurpose)
	o.Set("error", m.lastError)
	o.Set("configured", m.phase == PhaseConnected)
	o.Set("appInfo", m.appInfo)
	m.mu.Unlock()
	var version, path any
	if v := m.CLI.Version(m.bg()); v != "" {
		version = v
	}
	if p := m.CLI.Find(m.bg()); p != "" {
		path = p
	}
	o.Set("cliVersion", version)
	o.Set("cliPath", path)
	return o
}

func (m *Manager) setError(msg string) {
	m.mu.Lock()
	m.phase, m.lastError = PhaseError, msg
	m.mu.Unlock()
}

// StartConnect is startConnect. Like Node's it answers once the flow is
// waiting for a scan, or — when the app profile exists and only the user
// session is missing — once that device flow has finished.
func (m *Manager) StartConnect() (*jsonx.Object, error) {
	m.mu.Lock()
	switch m.phase {
	case PhaseInstalling, PhasePendingScan, PhaseFinalizing:
		m.mu.Unlock()
		return m.State(), nil
	}
	m.lastError, m.verificationURL, m.qrDataURL = nil, nil, nil
	m.phase = PhaseInstalling
	m.mu.Unlock()
	if _, err := m.CLI.EnsureInstalled(m.bg()); err != nil {
		m.setError(err.Error())
		return m.State(), nil
	}
	ok, err := m.isConfigured()
	if err != nil {
		return nil, err
	}
	if ok {
		m.ensureUserSessionAndConnect()
		return m.State(), nil
	}
	m.launchConfigInit()
	return m.State(), nil
}

// launchConfigInit runs `config init --new` in the background and turns
// the verification URL it prints into the QR.
func (m *Manager) launchConfigInit() {
	cli := m.CLI.Find(m.bg())
	if cli == "" {
		m.setError("lark-cli not installed")
		return
	}
	m.mu.Lock()
	m.phase, m.scanPurpose = PhasePendingScan, "app"
	m.mu.Unlock()
	cmd := exec.Command(cli, "config", "init", "--new", "--brand", m.Brand, "--name", "alma-"+m.Brand)
	cmd.Env = childEnv()
	cmd.Stdin = strings.NewReader("")
	outR, err1 := cmd.StdoutPipe()
	errR, err2 := cmd.StderrPipe()
	if err := errors.Join(err1, err2); err != nil {
		m.setError(err.Error())
		return
	}
	if err := cmd.Start(); err != nil {
		m.setError(spawnError(cli, err))
		return
	}
	m.mu.Lock()
	m.initProcess = cmd
	m.mu.Unlock()
	timeout := m.InitTimeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	hard := time.AfterFunc(timeout, func() { _ = cmd.Process.Kill() })

	var bufMu sync.Mutex
	var buf strings.Builder
	onData := func(d []byte) {
		bufMu.Lock()
		buf.WriteString(jsonx.DecodeUTF8(d))
		text := buf.String()
		bufMu.Unlock()
		m.mu.Lock()
		has := m.verificationURL != nil
		m.mu.Unlock()
		if has {
			return
		}
		if u := qrURLRE.FindString(stripAnsi(text)); u != "" {
			m.mu.Lock()
			if m.verificationURL == nil {
				m.verificationURL = u
				m.mu.Unlock()
				m.generateQR(u)
				return
			}
			m.mu.Unlock()
		}
	}
	var wg sync.WaitGroup
	for _, r := range []io.Reader{outR, errR} {
		wg.Add(1)
		go func(r io.Reader) {
			defer wg.Done()
			b := make([]byte, 32<<10)
			for {
				n, err := r.Read(b)
				if n > 0 {
					onData(b[:n])
				}
				if err != nil {
					return
				}
			}
		}(r)
	}
	go func() {
		wg.Wait()
		_ = cmd.Wait()
		hard.Stop()
		m.mu.Lock()
		m.initProcess = nil
		pending := m.phase == PhasePendingScan
		m.mu.Unlock()
		if !pending {
			return // cancelled
		}
		bufMu.Lock()
		out := buf.String()
		bufMu.Unlock()
		m.finalizeConnect(cmd.ProcessState.ExitCode(), out)
	}()
}

// sliceUnits is s.slice(from, to) in UTF-16 code units (to < 0: to the end).
func sliceUnits(s string, from, to int) string {
	u := utf16.Encode([]rune(s))
	if to < 0 || to > len(u) {
		to = len(u)
	}
	if from > to {
		return ""
	}
	return string(utf16.Decode(u[from:to]))
}

func (m *Manager) finalizeConnect(code int, output string) {
	m.mu.Lock()
	m.phase, m.verificationURL, m.qrDataURL = PhaseFinalizing, nil, nil
	m.mu.Unlock()
	if code != 0 {
		lines := strings.Split(jsonx.TrimJS(stripAnsi(output)), "\n")
		if len(lines) > 3 {
			lines = lines[len(lines)-3:]
		}
		tail := sliceUnits(strings.Join(lines, " "), 0, 300)
		if tail == "" {
			tail = "lark-cli config init exited with code " + jsonx.ToString(float64(code))
		}
		m.setError(tail)
		log.Printf("[LarkCli:%s] config init failed: %s", m.Brand, tail)
		return
	}
	ok, err := m.isConfigured()
	if err != nil {
		m.setError(err.Error())
		return
	}
	if ok {
		m.ensureUserSessionAndConnect()
		return
	}
	m.setError("连接验证失败：lark-cli 配置未生效")
}

// hasUserSession: a user identity (user_access_token) is persisted.
func (m *Manager) hasUserSession() bool {
	res, err := m.run([]string{"auth", "status"}, 15*time.Second, nil)
	if err != nil {
		return false
	}
	o, ok := jsonx.AsObject(ParseJSON(orOutput(res.Stdout, res.Stderr)))
	if !ok {
		return false
	}
	id, ok := jsonx.AsObject(o.Val("identities"))
	if !ok {
		return false
	}
	u, ok := jsonx.AsObject(id.Val("user"))
	return ok && u.Val("available") == true
}

// ensureUserSessionAndConnect runs the user device flow when the session
// is missing, then moves to connected.
func (m *Manager) ensureUserSessionAndConnect() bool {
	m.refreshAppInfo()
	if !m.hasUserSession() {
		m.mu.Lock()
		m.loginCancelled = false
		m.mu.Unlock()
		if err := m.runUserLogin(); err != nil {
			m.mu.Lock()
			cancelled := m.loginCancelled
			m.mu.Unlock()
			if cancelled {
				return false
			}
			m.setError(err.Error())
			log.Printf("[LarkCli:%s] user auth login failed: %s", m.Brand, err)
			return false
		}
	}
	m.mu.Lock()
	m.verificationURL, m.qrDataURL = nil, nil
	m.phase, m.lastError = PhaseConnected, nil
	cb := m.OnConnected
	m.mu.Unlock()
	if cb != nil {
		cb()
	}
	return true
}

var errCancelled = errors.New("cancelled")

func (m *Manager) cancelled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loginCancelled
}

// runUserLogin drives `auth login`'s device flow: the URL as a second QR
// (scanPurpose 'user'), then polls until the user identity lands or the
// device code expires.
func (m *Manager) runUserLogin() error {
	init, err := m.run([]string{"auth", "login", "--no-wait", "--json", "--domain", userLoginDomains}, 30*time.Second, nil)
	if err != nil {
		return err
	}
	data, _ := jsonx.AsObject(ParseJSON(orOutput(init.Stdout, init.Stderr)))
	var device, verify any
	if data != nil {
		device, verify = data.Val("device_code"), data.Val("verification_url")
	}
	if !jsonx.Truthy(device) || !jsonx.Truthy(verify) {
		tail := sliceUnits(jsonx.TrimJS(stripAnsi(orOutput(init.Stderr, init.Stdout))), 0, 200)
		if tail == "" {
			tail = "auth login 初始化失败"
		}
		return errors.New(tail)
	}
	expires := 600.0
	if n, ok := data.Val("expires_in").(float64); ok {
		expires = n
	}
	m.mu.Lock()
	m.verificationURL, m.scanPurpose = verify, "user"
	m.mu.Unlock()
	m.generateQR(jsonx.ToString(verify))
	m.mu.Lock()
	m.phase = PhasePendingScan
	m.mu.Unlock()
	interval := m.PollInterval
	if interval <= 0 {
		interval = 3 * time.Second
	}
	deadline := time.Now().Add(time.Duration(expires * float64(time.Second)))
	for time.Now().Before(deadline) {
		if m.cancelled() {
			return errCancelled
		}
		_, _ = m.run([]string{"auth", "login", "--device-code", jsonx.ToString(device)}, 30*time.Second, nil)
		if m.cancelled() {
			return errCancelled
		}
		if m.hasUserSession() {
			return nil
		}
		time.Sleep(interval)
	}
	return errors.New("用户授权超时，请重试 Drive/文档授权")
}

// generateQR is QRCode.toDataURL(url, {width: 320, margin: 2}).
func (m *Manager) generateQR(url string) {
	d, ok := qrpng.DataURL(url, 320, 2)
	if !ok {
		log.Printf("[LarkCli:%s] QR generation failed: data too long", m.Brand)
		return
	}
	m.mu.Lock()
	m.qrDataURL = d
	m.mu.Unlock()
}

// Cancel is cancelConnect: stops `config init` and the user poll loop and
// returns a waiting or failed flow to idle.
func (m *Manager) Cancel() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loginCancelled = true
	if m.initProcess != nil {
		_ = m.initProcess.Process.Kill()
		m.initProcess = nil
	}
	switch m.phase {
	case PhasePendingScan, PhaseInstalling, PhaseError:
		m.phase = PhaseIdle
		m.verificationURL, m.qrDataURL, m.lastError = nil, nil, nil
	}
}

// Disconnect removes this brand's profile (tokens and app config): auth
// logout, profile remove, and config remove when the profile survived.
func (m *Manager) Disconnect() {
	m.Cancel()
	if m.CLI.Find(m.bg()) == "" {
		m.mu.Lock()
		m.phase = PhaseIdle
		m.mu.Unlock()
		return
	}
	m.configured()
	m.mu.Lock()
	name := m.profileName
	m.mu.Unlock()
	if jsonx.Truthy(name) {
		yes := "y\n"
		_, _ = m.run([]string{"auth", "logout"}, 20*time.Second, &yes)
		_, _ = m.CLI.Run(m.bg(), []string{"profile", "remove", jsonx.ToString(name)}, 20*time.Second, "", &yes)
		if m.configured() {
			_, _ = m.run([]string{"config", "remove"}, 20*time.Second, &yes)
			m.configured()
		}
	}
	m.mu.Lock()
	m.profileName, m.appInfo, m.phase = nil, nil, PhaseIdle
	m.mu.Unlock()
}
