package herdr

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Where a pi keeps its sessions is not always ~/.pi/agent/sessions: its
// flags, its environment and its settings can each name another folder, and
// `--no-session` keeps none. pi wipes its own command line as it starts, so
// the flags are read from the command its terminal was started with, which
// hc keeps, and the variables from the process (X: @shenggxhz).

// piOptions is what a command line says of where its pi keeps its sessions.
type piOptions struct {
	sessionDir, agentDir string
	// session is what `--session` names, an id or a file.
	session   string
	noSession bool
}

const (
	piAgentDirEnv   = "PI_CODING_AGENT_DIR"
	piSessionDirEnv = "PI_CODING_AGENT_SESSION_DIR"
)

// termArgv is the command a terminal was started with.
func termArgv(t *jsonx.Object) []string {
	raw, ok := t.Val("argv").([]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// shellScriptText is the script of `sh -c script`; ok false when argv is no
// such command.
func shellScriptText(argv []string) (string, bool) {
	if len(argv) < 3 || !shells[programName(argv[0])] {
		return "", false
	}
	for i := 1; i < len(argv); i++ {
		a := argv[i]
		if a == "-o" || a == "+o" || a == "-O" || a == "+O" || a == "--rcfile" || a == "--init-file" {
			i++
			continue
		}
		if !strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "+") {
			return "", false
		}
		if strings.HasPrefix(a, "--") || !strings.Contains(a, "c") {
			continue
		}
		for i++; i < len(argv); i++ {
			if !strings.HasPrefix(argv[i], "-") {
				return argv[i], true
			}
		}
	}
	return "", false
}

// runsScript says a terminal's shell was started for a command or a script
// of its own, so it is not one the person types into: what runs under it is
// what the terminal is for.
func runsScript(t *jsonx.Object) bool {
	argv := termArgv(t)
	if len(argv) < 2 || !shells[programName(argv[0])] {
		return false
	}
	if _, ok := shellScriptText(argv); ok {
		return true
	}
	for i := 1; i < len(argv); i++ {
		switch a := argv[i]; {
		case a == "-s" || a == "-i" || strings.HasPrefix(a, "--rcfile") || a == "--init-file":
			return false
		case !strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "+"):
			return true
		}
	}
	return false
}

// shellMayHoldAgent says the agent of a terminal at a shell is to be looked
// for below it: on Windows, where hc names the shell whatever runs in it, and
// where the shell runs a command of its own. (Another machine's pids are its
// own: they name nothing in this one's list.)
func shellMayHoldAgent(windows bool, t *jsonx.Object) bool {
	return IsShellTerminal(t) && MachineOf(addressOf(t)) == "" && (windows || runsScript(t))
}

var piAssignRe = lazyre.New(`^([A-Za-z_][A-Za-z0-9_]*)=`)

// commandsOf is the commands of a command line's words, split where the
// shell would.
func commandsOf(words []string) [][]string {
	var out [][]string
	from := 0
	for i := 0; i <= len(words); i++ {
		if i < len(words) {
			switch words[i] {
			case "&&", "||", ";", "|", "&":
			default:
				continue
			}
		}
		if i > from {
			out = append(out, words[from:i])
		}
		from = i + 1
	}
	return out
}

// isPiProgram says word names pi or omp: the program, or the script of it a
// runtime runs.
func isPiProgram(word string) bool {
	if herdrtranscript.IsPiAgent(programName(word)) {
		return true
	}
	return piPackageRe.MatchString(word)
}

var piPackageRe = lazyre.New(`[\\/@]pi-coding-agent([\\/@]|$)`)

// piRunners start the program named after them.
var piRunners = map[string]bool{
	"env": true, "exec": true, "command": true, "nohup": true, "time": true, "nice": true,
	"node": true, "bun": true, "deno": true, "npx": true, "bunx": true, "pnpx": true, "pnpm": true, "yarn": true,
	"run": true, "dlx": true, "x": true, "mise": true, "volta": true, "caffeinate": true,
	"then": true, "else": true, "do": true, "{": true, "!": true,
}

// piOptionsOf reads the options of the pi one command starts, and which of
// its words names it; -1 when it starts none.
func piOptionsOf(command []string) (o piOptions, at int) {
	for i, w := range command {
		if m := piAssignRe.FindStringSubmatch(w); m != nil {
			o.set(m[1], w[len(m[0]):])
			continue
		}
		if isPiProgram(w) {
			o.flags(command[i+1:])
			return o, i
		}
		if !piRunners[programName(w)] && !strings.HasPrefix(w, "-") {
			break
		}
	}
	return piOptions{}, -1
}

func (o *piOptions) set(name, value string) {
	switch name {
	case piAgentDirEnv:
		o.agentDir = value
	case piSessionDirEnv:
		o.sessionDir = value
	}
}

// flags reads pi's flags out of the words after its name.
func (o *piOptions) flags(words []string) {
	for i := 0; i < len(words); i++ {
		name, value, joined := strings.Cut(words[i], "=")
		switch name {
		case "--":
			return
		case "--no-session":
			o.noSession = true
			continue
		case "--session-dir", "--agent-dir", "--session":
		default:
			if !joined && herdrtranscript.PiFlagTakesValue(name) {
				i++
			}
			continue
		}
		if !joined {
			if i++; i >= len(words) {
				return
			}
			value = words[i]
		}
		switch name {
		case "--session-dir":
			o.sessionDir = value
		case "--agent-dir":
			o.agentDir = value
		case "--session":
			o.session = value
		}
	}
}

// piCommandOf is the command that started the pi in terminal t, from the
// pi's name on, and its options; nil when it isn't known. A shell the
// person types into says nothing of it, nor does a script that starts
// several pis.
func piCommandOf(t *jsonx.Object, home string) ([]string, piOptions) {
	argv := termArgv(t)
	if len(argv) == 0 {
		return nil, piOptions{}
	}
	if text, ok := shellScriptText(argv); ok {
		var command []string
		var o piOptions
		for _, c := range commandsOf(shellWords(text)) {
			of, at := piOptionsOf(c)
			if at < 0 {
				continue
			}
			if command != nil {
				return nil, piOptions{}
			}
			command, o = c[at:], of
		}
		o.sessionDir, o.agentDir = shellHome(o.sessionDir, home), shellHome(o.agentDir, home)
		return command, o
	}
	if shells[programName(argv[0])] {
		return nil, piOptions{}
	}
	if o, at := piOptionsOf(argv); at >= 0 {
		return argv[at:], o
	}
	// A script of the person's that is a pi with more to it (`exec pi "$@"`).
	var o piOptions
	o.flags(argv[1:])
	return append([]string{"pi"}, argv[1:]...), o
}

// piLaunchOptions is the options of the pi in terminal t, from its own
// command line (which omp keeps and pi wipes), else the terminal's.
func piLaunchOptions(t *jsonx.Object, own []string, home string) piOptions {
	if len(own) > 1 && strings.TrimSpace(strings.Join(own[1:], "")) != "" {
		if o, at := piOptionsOf(own); at >= 0 {
			return o
		}
	}
	_, o := piCommandOf(t, home)
	return o
}

// piLaunchPrompt is the prompt the pi in terminal t was started with, for
// matching against a session's first message; "" for none.
func piLaunchPrompt(t *jsonx.Object, home string) string {
	command, _ := piCommandOf(t, home)
	return herdrtranscript.PiArgvPrompt(command)
}

// shellHome is a folder as a script writes it, with $HOME in its place; ""
// when it needs another variable, which only the shell knew.
func shellHome(p, home string) string {
	if !strings.ContainsAny(p, "$`") {
		return p
	}
	known := !strings.Contains(p, "`") && !strings.Contains(p, "$(")
	p = os.Expand(p, func(name string) string {
		if name != "HOME" {
			known = false
		}
		return home
	})
	if !known {
		return ""
	}
	return p
}

// piPath is a folder as pi takes it: `~` for home, a file URL, or a path
// from the folder it works in. "" for none.
func piPath(p, home, cwd string) string {
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "file://") {
		u, err := url.Parse(p)
		if err != nil {
			return ""
		}
		p = filepath.FromSlash(u.Path)
	}
	if p == "~" {
		p = home
	} else if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		p = filepath.Join(home, p[2:])
	}
	if !filepath.IsAbs(p) {
		if cwd == "" {
			return ""
		}
		p = filepath.Join(cwd, p)
	}
	return filepath.Clean(p)
}

// piEnvAt is what the environment of a pi process says, read at at.
type piEnvAt struct {
	at  float64
	env map[string]string
}

// piEnvMs is how long an environment read is good for: a script that ends
// in `exec pi` is the same process with another environment.
const piEnvMs = 30_000

func (s *CoreSessions) piEnv(pid float64) map[string]string {
	if pid == 0 || s.d.ProcessEnv == nil {
		return nil
	}
	now := s.now()
	kept, had := s.piEnvs[pid]
	if had && now-kept.at < piEnvMs && now >= kept.at {
		return kept.env
	}
	env := s.d.ProcessEnv(int(pid), piAgentDirEnv, piSessionDirEnv)
	if len(env) == 0 && had {
		env = kept.env // not read this time
	}
	if s.piEnvs == nil {
		s.piEnvs = map[float64]piEnvAt{}
	}
	s.piEnvs[pid] = piEnvAt{now, env}
	return env
}

// piPlace is where the pi in p keeps its sessions, and whether it was told
// to keep none. Of a flag, a variable and a setting pi takes the first.
func (s *CoreSessions) piPlace(p *sessPane) (folder herdrtranscript.PiFolder, unsaved bool) {
	home := s.d.Home
	o := piLaunchOptions(p.t, p.argv, home)
	env := s.piEnv(p.pid)
	for name, v := range env {
		if name == piAgentDirEnv && o.agentDir == "" {
			o.agentDir = v
		}
		if name == piSessionDirEnv && o.sessionDir == "" {
			o.sessionDir = v
		}
	}
	agentDir := piPath(o.agentDir, home, p.cwd)
	sessionDir := piPath(o.sessionDir, home, p.cwd)
	if sessionDir == "" && p.kind() == "pi" {
		dir := agentDir
		if dir == "" {
			dir = filepath.Join(home, ".pi", "agent")
		}
		sessionDir = piPath(piSettingsSessionDir(filepath.Join(dir, "settings.json")), home, p.cwd)
	}
	return herdrtranscript.PiFolderAt(home, p.cwd, p.kind(), sessionDir, agentDir), o.noSession
}

// piSettingsSessionDir is the `sessionDir` of pi's settings in file, kept
// while the file is unchanged.
func piSettingsSessionDir(file string) string {
	fi, err := os.Stat(file)
	piSettings.mu.Lock()
	defer piSettings.mu.Unlock()
	if err != nil {
		delete(piSettings.m, file)
		return ""
	}
	if kept, ok := piSettings.m[file]; ok && kept.size == fi.Size() && kept.at.Equal(fi.ModTime()) {
		return kept.dir
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	var v struct {
		SessionDir any `json:"sessionDir"`
	}
	_ = json.Unmarshal(raw, &v)
	dir, _ := v.SessionDir.(string)
	if piSettings.m == nil || len(piSettings.m) >= 64 {
		piSettings.m = map[string]piSettingsSeen{}
	}
	piSettings.m[file] = piSettingsSeen{size: fi.Size(), at: fi.ModTime(), dir: strings.Clone(dir)}
	return dir
}

type piSettingsSeen struct {
	size int64
	at   time.Time
	dir  string
}

var piSettings struct {
	mu sync.Mutex
	m  map[string]piSettingsSeen
}
