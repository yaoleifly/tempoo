package herdr

// herdr P1: whether herdr is online, read the way Node's hub does it
// (hub.ts refresh → read()), so that a lazy boot leaves Node down while
// herdr is on the machine but not running, and wakes it once herdr answers.
// The old herdr is online when session.snapshot answers with a snapshot,
// Herdr Core when terminal.list answers; either one is enough. Candidates
// are client.ts herdrSocketCandidates and core-client.ts
// herdrCoreSocketCandidates over Alma's environment and, once read, the
// login shell's (readLoginShellEnv), with Windows' named pipes.

import (
	"encoding/json"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Env is one environment's lookup.
type Env func(string) string

// Probe reads whether herdr answers.
type Probe struct {
	Env  Env    // Alma's own environment (Node's process.env)
	Home string // os.homedir()
	GOOS string
	// Shell is the login shell's herdr variables, nil until read.
	Shell func() Env
	// Call makes one request on a socket (a path made IPCPath) and returns
	// the answer line; ipcCall by default, a fake in tests.
	Call func(socket, line string, timeout time.Duration) (string, error)
	// Pipes lists \\.\pipe\ (Windows); windowsPipes by default.
	Pipes func() []string
	// Exists is fs.existsSync; os.Stat by default.
	Exists func(string) bool
}

// Result is one probe's answer.
type Result struct {
	Online  bool
	Missing bool   // no socket at all for either herdr (Node polls slowly then)
	Where   string // the socket that answered
}

func (p *Probe) envs() []Env {
	out := []Env{p.Env}
	if p.Shell != nil {
		if sh := p.Shell(); sh != nil {
			out = append(out, sh)
		}
	}
	return out
}

func (p *Probe) exists(s string) bool {
	if p.Exists != nil {
		return p.Exists(s)
	}
	_, err := os.Stat(s)
	return err == nil
}

// CoreBinary is HerdrCoreSetup.binary(): the installed herdr-core, "" when
// there is none.
func CoreBinary(env Env, home, goos string) string {
	for _, b := range coreBinaryCandidates(env, home, goos) {
		if _, err := os.Stat(b); err == nil {
			return b
		}
	}
	return ""
}

// present is client.ts socketPresent.
func (p *Probe) present(s string) bool {
	if p.GOOS == "windows" && pipePath.MatchString(s) {
		return true
	}
	return p.exists(s) || (p.GOOS == "windows" && p.exists(strings.ReplaceAll(IPCPath(s, p.GOOS), "/", `\`)))
}

// IPCPath is client.ts ipcPath: herdr on Windows listens on the named pipe
// called after the path.
func IPCPath(socket, goos string) string {
	if goos != "windows" || pipePath.MatchString(socket) {
		return socket
	}
	return `\\.\pipe\` + socket
}

// OldSockets is herdrSocketCandidates(envs), or the one session socket
// under ALMA_HERDR_SESSION.
func (p *Probe) OldSockets() []string {
	if s := p.Env("ALMA_HERDR_SESSION"); s != "" {
		return []string{herdrSocketPath(s, p.Env, p.Home, p.GOOS)}
	}
	var out []string
	for _, e := range p.envs() {
		out = append(out, herdrSocketPath(e("HERDR_SESSION"), e, p.Home, p.GOOS))
		if e("HERDR_SESSION") != "" {
			out = append(out, herdrSocketPath("", e, p.Home, p.GOOS))
		}
	}
	out = append(out, herdrSocketPath("", func(string) string { return "" }, p.Home, p.GOOS))
	return dedupe(out)
}

// CoreSockets is herdrCoreSocketCandidates(envs); none under
// ALMA_HERDR_SESSION (no core then).
func (p *Probe) CoreSockets() []string {
	if p.Env("ALMA_HERDR_SESSION") != "" {
		return nil
	}
	var out []string
	session := func(e Env) string {
		if s := e("HC_SESSION"); s != "" && sessionName.MatchString(s) {
			return s
		}
		return "default"
	}
	if p.GOOS == "windows" {
		pipes := p.Pipes
		if pipes == nil {
			pipes = windowsPipes
		}
		var listed []string
		for _, n := range pipes() {
			if corePipe.MatchString(n) && !holderName.MatchString(n) {
				listed = append(listed, n)
			}
		}
		var sessions []string
		for _, e := range p.envs() {
			if s := e("HC_SOCKET"); s != "" {
				out = append(out, s)
			}
			if s := coreConfiguredSocket(e, p.Home, p.GOOS); s != "" {
				out = append(out, s)
			}
			u := e("USERNAME")
			if u == "" {
				u = username()
			}
			sessions = append(sessions, session(e))
			if u != "" {
				out = append(out, `\\.\pipe\herdr-core-`+corePipeUser(u)+"-"+session(e)+".sock")
			}
		}
		rank := func(name string) int {
			l := strings.ToLower(name)
			for i, s := range sessions {
				if strings.HasSuffix(l, "-"+strings.ToLower(s)+".sock") {
					return i
				}
			}
			if strings.HasSuffix(l, "-default.sock") {
				return len(sessions)
			}
			return len(sessions) + 1
		}
		sort.SliceStable(listed, func(i, j int) bool { return rank(listed[i]) < rank(listed[j]) })
		for _, n := range listed {
			out = append(out, `\\.\pipe\`+n)
		}
		return dedupe(out)
	}
	var roots []string
	for _, e := range p.envs() {
		if s := e("HC_SOCKET"); s != "" {
			out = append(out, s)
		}
		if s := coreConfiguredSocket(e, p.Home, p.GOOS); s != "" {
			out = append(out, s)
		}
		ss := session(e)
		for _, base := range []string{e("XDG_RUNTIME_DIR"), e("XDG_STATE_HOME")} {
			if base == "" {
				continue
			}
			roots = append(roots, filepath.Join(base, "herdr-core"))
			out = append(out, filepath.Join(base, "herdr-core", ss, ss+".sock"), filepath.Join(base, "herdr-core", ss+".sock"))
		}
	}
	state := filepath.Join(p.Home, ".local", "state", "herdr-core")
	roots = append(roots, state)
	out = append(out, filepath.Join(state, "default", "default.sock"))
	for _, r := range roots {
		out = append(out, p.sessionSockets(r)...)
	}
	return dedupe(out)
}

var (
	corePipe   = lazyre.New(`(?i)^herdr-core-.+\.sock$`)
	holderName = lazyre.New(`(?i)\.holder\.`)
)

// sessionSockets is core-client.ts sessionSockets.
func (p *Probe) sessionSockets(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var dirs, files []string
	for _, d := range entries {
		if d.IsDir() {
			dirs = append(dirs, filepath.Join(root, d.Name(), d.Name()+".sock"))
		} else if strings.HasSuffix(d.Name(), ".sock") && !strings.Contains(d.Name(), ".holder.") {
			files = append(files, filepath.Join(root, d.Name()))
		}
	}
	var out []string
	for _, s := range append(dirs, files...) {
		if p.present(s) {
			out = append(out, s)
		}
	}
	return out
}

func username() string {
	if u, err := user.Current(); err == nil {
		name := u.Username
		if i := strings.LastIndexByte(name, '\\'); i >= 0 {
			name = name[i+1:] // os.userInfo().username has no domain
		}
		return name
	}
	return ""
}

// Check is one refresh's read of both herdrs.
func (p *Probe) Check() Result {
	call := p.Call
	if call == nil {
		call = ipcCall
	}
	oldMissing, coreMissing := true, true
	for _, s := range p.OldSockets() {
		if !p.present(s) {
			continue
		}
		oldMissing = false
		if ans, err := call(IPCPath(s, p.GOOS), `{"id":"alma:1","method":"session.snapshot","params":{}}`, 5*time.Second); err == nil && oldAnswers(ans) {
			return Result{Online: true, Where: s}
		}
	}
	for _, s := range p.CoreSockets() {
		if !p.present(s) {
			continue
		}
		coreMissing = false
		if ans, err := call(IPCPath(s, p.GOOS), `{"jsonrpc":"2.0","id":1,"method":"terminal.list","params":{}}`, 5*time.Second); err == nil && coreAnswers(ans) {
			return Result{Online: true, Where: s}
		}
	}
	return Result{Missing: oldMissing && coreMissing}
}

// oldAnswers is HerdrClient.snapshot succeeding: no error, a snapshot.
func oldAnswers(line string) bool {
	var r struct {
		Error  json.RawMessage `json:"error"`
		Result *struct {
			Snapshot json.RawMessage `json:"snapshot"`
		} `json:"result"`
	}
	if json.Unmarshal([]byte(line), &r) != nil || jsTruthy(r.Error) || r.Result == nil {
		return false
	}
	return jsTruthy(r.Result.Snapshot)
}

// coreAnswers is terminal.list answering without an error.
func coreAnswers(line string) bool {
	var r struct {
		Error json.RawMessage `json:"error"`
	}
	return json.Unmarshal([]byte(line), &r) == nil && !jsTruthy(r.Error)
}

// jsTruthy: a JSON value JavaScript reads as true (absent is false).
func jsTruthy(v json.RawMessage) bool {
	s := strings.TrimSpace(string(v))
	switch s {
	case "", "null", "false", "0", `""`, "-0":
		return false
	}
	return true
}
