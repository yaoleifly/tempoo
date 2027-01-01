package herdrtranscript

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The models a Claude Code session has been configured with, for the
// phone's model picker (electron/herdr/claude-models.ts): what the `/model`
// aliases map to and which other model IDs the user set up, from the Claude
// process's environment and the `env` of its settings files (user, project,
// local, managed; the later winning).

// ModelAliases is MODEL_ALIASES.
var ModelAliases = []string{"fable", "opus", "sonnet", "haiku"}

var aliasNames = func() map[string]bool {
	m := map[string]bool{"default": true, "best": true, "opusplan": true}
	for _, a := range ModelAliases {
		m[a] = true
		m[a+"[1m]"] = true
	}
	return m
}()

// ModelConfig is ClaudeModelConfig.
type ModelConfig struct {
	// Aliases is the model each alias runs, in ModelAliases order.
	Aliases    [][2]string
	Configured []string
	Default    *string
	// Start is what a session starts on, an alias as is when the user
	// didn't point it elsewhere ("opus"); Effort the effort it starts with.
	// The chat names them until the first reply does.
	Start  *string
	Effort *string
}

// JS is the config as res.json writes it.
func (c *ModelConfig) JS() *jsonx.Object {
	a := jsonx.NewObject()
	for _, kv := range c.Aliases {
		a.Set(kv[0], kv[1])
	}
	conf := make([]any, len(c.Configured))
	for i, m := range c.Configured {
		conf[i] = m
	}
	o := jsonx.NewObject()
	o.Set("aliases", a)
	o.Set("configured", conf)
	for _, kv := range []struct {
		k string
		v *string
	}{{"default", c.Default}, {"start", c.Start}, {"effort", c.Effort}} {
		if kv.v == nil {
			o.Set(kv.k, nil)
		} else {
			o.Set(kv.k, *kv.v)
		}
	}
	return o
}

// text is `typeof v === 'string' && v.trim() ? v.trim() : null`.
func text(v any) (string, bool) {
	s, ok := v.(string)
	if !ok {
		return "", false
	}
	s = trim(s)
	return s, s != ""
}

// IsModelAlias is isModelAlias.
func IsModelAlias(name string) bool { return aliasNames[jsLower(trim(name))] }

// ModelConfigOf is claudeModelConfig: the config from a Claude process's
// environment, its settings layers (lowest first), its `--model` and its
// `--effort`; nil when nothing is configured.
func ModelConfigOf(processEnv map[string]string, layers []any, argvModel, argvEffort *string) (c *ModelConfig, err error) {
	defer guard(&err)
	return modelConfig(processEnv, layers, argvModel, argvEffort), nil
}

func modelConfig(processEnv map[string]string, layers []any, argvModel, argvEffort *string) *ModelConfig {
	env := map[string]string{}
	for k, v := range processEnv {
		env[k] = v
	}
	var settingsModel, settingsEffort *string
	var available []string
	for _, layer := range layers {
		lo, ok := jsonx.AsObject(layer)
		if !ok {
			continue // only objects reach here; arrays hold no env or model
		}
		if e, ok := jsonx.AsObject(lo.Val("env")); ok {
			for _, k := range e.Keys() {
				if v, ok := e.Val(k).(string); ok {
					env[k] = v
				}
			}
		}
		if m, ok := text(lo.Val("model")); ok {
			settingsModel = &m
		}
		if e, ok := text(lo.Val("effortLevel")); ok {
			settingsEffort = &e
		}
		if arr, ok := lo.Val("availableModels").([]any); ok {
			available = []string{}
			for _, v := range arr {
				if m, ok := text(v); ok {
					available = append(available, m)
				}
			}
		}
	}
	envText := func(k string) *string {
		v, has := env[k]
		if !has {
			return nil
		}
		if m, ok := text(v); ok {
			return &m
		}
		return nil
	}
	c := &ModelConfig{Configured: []string{}}
	aliases := map[string]string{}
	for _, a := range ModelAliases {
		if m := envText("ANTHROPIC_DEFAULT_" + strings.ToUpper(a) + "_MODEL"); m != nil && !IsModelAlias(*m) {
			aliases[a] = *m
			c.Aliases = append(c.Aliases, [2]string{a, *m})
		}
	}
	resolve := func(name string) string {
		base := strings.TrimSuffix(jsLower(name), "[1m]")
		if slices.Contains(ModelAliases, base) {
			if m, ok := aliases[base]; ok {
				return m
			}
		}
		return name
	}
	var startOn *string
	if argvModel != nil {
		if m, ok := text(*argvModel); ok {
			startOn = &m
		}
	}
	if startOn == nil {
		startOn = envText("ANTHROPIC_MODEL")
	}
	if startOn == nil {
		startOn = settingsModel
	}
	mapped := map[string]bool{}
	for _, kv := range c.Aliases {
		mapped[jsLower(kv[1])] = true
	}
	seen := map[string]bool{}
	candidates := []*string{startOn, envText("ANTHROPIC_MODEL"), settingsModel, envText("ANTHROPIC_CUSTOM_MODEL_OPTION")}
	for i := range available {
		candidates = append(candidates, &available[i])
	}
	candidates = append(candidates, envText("ANTHROPIC_SMALL_FAST_MODEL"))
	for _, m := range candidates {
		if m == nil || *m == "" || IsModelAlias(*m) {
			continue
		}
		key := jsLower(*m)
		if mapped[key] || seen[key] {
			continue
		}
		seen[key] = true
		c.Configured = append(c.Configured, *m)
	}
	if startOn != nil && !(IsModelAlias(*startOn) && resolve(*startOn) == *startOn) {
		d := resolve(*startOn)
		c.Default = &d
	}
	// "default" is the account's own model, which nothing here names.
	if startOn != nil && jsLower(*startOn) != "default" {
		st := resolve(*startOn)
		c.Start = &st
	}
	level := func(v *string) *string {
		if v == nil {
			return nil
		}
		t, ok := text(*v)
		if !ok || jsLower(t) == "unset" {
			return nil
		}
		t = jsLower(t)
		return &t
	}
	c.Effort = level(argvEffort)
	if c.Effort == nil {
		c.Effort = level(envText("CLAUDE_CODE_EFFORT_LEVEL"))
	}
	if c.Effort == nil {
		c.Effort = level(settingsEffort)
	}
	if len(c.Aliases) == 0 && len(c.Configured) == 0 && c.Default == nil && c.Start == nil && c.Effort == nil {
		return nil
	}
	return c
}

// readJSONObject is readJson: a file's JSON when it is an object. It is
// shared by everyone who asks, and only to be read.
//
// Claude's settings files are asked for by every Claude pane whose
// transcript names no permission mode, on every look at the agents: what a
// file held is kept while it is the same file, of the same size and time.
func readJSONObject(file string) (any, bool) {
	fi, err := os.Stat(file)
	if err != nil {
		return nil, false
	}
	jsonFiles.Lock()
	kept, ok := jsonFiles.m[file]
	jsonFiles.Unlock()
	if ok && kept.fi.Size() == fi.Size() && kept.fi.ModTime().Equal(fi.ModTime()) && os.SameFile(kept.fi, fi) {
		return kept.v, kept.v != nil
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, false
	}
	var v any
	if j, ok := parseJSON(b); ok {
		if o, isObj := jsonx.AsObject(j); isObj {
			jsonx.Share(o)
			v = j
		}
	}
	// One written just now may be written again within the same tick of the
	// file system's clock, and one that grew since the look is another.
	if time.Since(fi.ModTime()) > jsonFileSettled && int64(len(b)) == fi.Size() {
		jsonFiles.Lock()
		if jsonFiles.m == nil || len(jsonFiles.m) >= jsonFilesMost {
			jsonFiles.m = map[string]jsonFile{}
		}
		jsonFiles.m[file] = jsonFile{fi, v}
		jsonFiles.Unlock()
	}
	return v, v != nil
}

const (
	jsonFileSettled = 2 * time.Second
	jsonFilesMost   = 256
)

// jsonFile is what a file held (nil: no object) when it was fi.
type jsonFile struct {
	fi os.FileInfo
	v  any
}

var jsonFiles struct {
	sync.Mutex
	m map[string]jsonFile
}

// ManagedSettingsPath is managedSettingsPath.
func ManagedSettingsPath(goos string) string {
	switch goos {
	case "darwin":
		return "/Library/Application Support/ClaudeCode/managed-settings.json"
	case "linux":
		return "/etc/claude-code/managed-settings.json"
	case "windows":
		return `C:\Program Files\ClaudeCode\managed-settings.json`
	}
	return ""
}

// SettingsLayers is claudeSettingsLayers: a session's settings files,
// lowest first: user, project, local, managed ("" for none).
func SettingsLayers(configDir, projectDir, managed string) []any {
	files := []string{filepath.Join(configDir, "settings.json")}
	if projectDir != "" {
		files = append(files, filepath.Join(projectDir, ".claude", "settings.json"), filepath.Join(projectDir, ".claude", "settings.local.json"))
	}
	if managed != "" {
		files = append(files, managed)
	}
	out := []any{}
	for _, f := range files {
		if j, ok := readJSONObject(f); ok {
			out = append(out, j)
		}
	}
	return out
}

// ConfigDirOfTranscript is configDirOfTranscript:
// `<config>/projects/<folder>/<session>.jsonl` → `<config>`; "" otherwise.
func ConfigDirOfTranscript(file string) string {
	projects := filepath.Dir(filepath.Dir(file))
	if filepath.Base(projects) != "projects" {
		return ""
	}
	return filepath.Dir(projects)
}

// Process is ClaudeProcess: the model and effort variables of a Claude's
// environment, in the order first set, its `--model` and its `--effort`.
type Process struct {
	Env    [][2]string
	Model  *string
	Effort *string
}

func (p *Process) set(k, v string) {
	for i := range p.Env {
		if p.Env[i][0] == k {
			p.Env[i][1] = v
			return
		}
	}
	p.Env = append(p.Env, [2]string{k, v})
}

func (p *Process) envMap() map[string]string {
	m := map[string]string{}
	if p != nil {
		for _, kv := range p.Env {
			m[kv[0]] = kv[1]
		}
	}
	return m
}

// JS is the process as JSON.stringify writes it, for tests.
func (p *Process) JS() *jsonx.Object {
	e := jsonx.NewObject()
	for _, kv := range p.Env {
		e.Set(kv[0], kv[1])
	}
	o := jsonx.NewObject()
	o.Set("env", e)
	if p.Model == nil {
		o.Set("model", nil)
	} else {
		o.Set("model", *p.Model)
	}
	if p.Effort != nil {
		o.Set("effort", *p.Effort)
	}
	return o
}

const modelVar = `(?:ANTHROPIC_(?:MODEL|SMALL_FAST_MODEL|CUSTOM_MODEL_OPTION|DEFAULT_[A-Z]+_MODEL)|CLAUDE_CODE_EFFORT_LEVEL)`

var (
	reEnv       = re(`(?:^|\s)(` + modelVar + `)=(\S*)`)
	reModelVar  = lazyre.New(`^` + modelVar + `$`)
	reArgvModel = re(`(?:^|\s)--model(?:=|\s+)(\S+)`)
	reArgvEffort = re(`(?:^|\s)--effort(?:=|\s+)(\S+)`)
	reEnvStart  = re(`\s[A-Za-z_][A-Za-z0-9_]*=`)
)

// ParseProcessLine is parseProcessLine: macOS `ps -E` prints the command
// line, then the environment, space-joined.
func ParseProcessLine(line string) *Process {
	p := &Process{}
	for _, m := range reEnv.FindAllStringSubmatch(line, -1) {
		p.set(m[1], m[2])
	}
	argv := line
	if loc := reEnvStart.FindStringIndex(line); loc != nil {
		argv = line[:loc[0]]
	}
	if m := reArgvModel.FindStringSubmatch(argv); m != nil {
		p.Model = &m[1]
	}
	if m := reArgvEffort.FindStringSubmatch(argv); m != nil && m[1] != "" {
		p.Effort = &m[1]
	}
	return p
}

// ParseProcFiles is parseProcFiles: Linux's `/proc/<pid>/environ` and
// `cmdline`, NUL-separated.
func ParseProcFiles(environ, cmdline string) *Process {
	p := &Process{}
	for _, kv := range strings.Split(environ, "\x00") {
		if i := strings.IndexByte(kv, '='); i > 0 && reModelVar.MatchString(kv[:i]) {
			p.set(kv[:i], kv[i+1:])
		}
	}
	argv := strings.Split(cmdline, "\x00")
	for i, a := range argv {
		if a == "--model" && i+1 < len(argv) && argv[i+1] != "" {
			m := argv[i+1]
			p.Model = &m
		} else if strings.HasPrefix(a, "--model=") {
			if m := a[8:]; m != "" {
				p.Model = &m
			} else {
				p.Model = nil
			}
		} else if a == "--effort" && i+1 < len(argv) && argv[i+1] != "" {
			e := argv[i+1]
			p.Effort = &e
		} else if strings.HasPrefix(a, "--effort=") {
			if e := a[9:]; e != "" {
				p.Effort = &e
			} else {
				p.Effort = nil
			}
		}
	}
	return p
}

const modelsTTL = 10 * time.Second

type pidEntry struct {
	done chan struct{}
	proc *Process
}

// ModelReader is ClaudeModelConfigReader: a session's model config, read at
// most every ten seconds per session; a process's environment once per pid.
type ModelReader struct {
	// ReadProc reads a Claude process; nil for none.
	ReadProc func(pid int) *Process
	// Alive says whether a pid runs.
	Alive func(pid int) bool
	// Managed is the managed settings file, "" for none.
	Managed string
	Now     func() time.Time

	mu        sync.Mutex
	bySession map[string]sessionHit
	sessOrder []string
	byPid     map[int]*pidEntry
	pidOrder  []int
}

type sessionHit struct {
	at     time.Time
	config *ModelConfig
}

// NewModelReader is the reader the chat route uses: this OS's processes and
// managed settings.
func NewModelReader() *ModelReader {
	return &ModelReader{ReadProc: readProcess, Alive: pidAlive, Managed: ManagedSettingsPath(runtime.GOOS), Now: time.Now}
}

// Get is ClaudeModelConfigReader.get; cwd nil is null.
func (r *ModelReader) Get(transcriptPath, sessionID string, cwd *string) (c *ModelConfig, err error) {
	defer guard(&err)
	now := r.Now()
	r.mu.Lock()
	if r.bySession == nil {
		r.bySession = map[string]sessionHit{}
		r.byPid = map[int]*pidEntry{}
	}
	if hit, ok := r.bySession[sessionID]; ok && now.Sub(hit.at) < modelsTTL {
		r.mu.Unlock()
		return hit.config, nil
	}
	r.mu.Unlock()
	var config *ModelConfig
	if configDir := ConfigDirOfTranscript(transcriptPath); configDir != "" {
		all := LiveSessions([]string{configDir}, r.Alive)
		var live *LiveClaude
		for i := range all {
			if all[i].ID == sessionID {
				live = &all[i]
				break
			}
		}
		if live == nil && cwd != nil && *cwd != "" {
			want := SamePath(*cwd)
			var in []int
			for i := range all {
				if all[i].Cwd == want {
					in = append(in, i)
				}
			}
			if len(in) == 1 {
				live = &all[in[0]]
			}
		}
		var proc *Process
		if live != nil && live.PID != 0 {
			proc = r.process(live.PID)
		}
		project := ""
		if live != nil {
			project = live.Cwd
		} else if cwd != nil {
			project = *cwd
		}
		var argv, argvEffort *string
		if proc != nil {
			argv, argvEffort = proc.Model, proc.Effort
		}
		config = modelConfig(proc.envMap(), SettingsLayers(configDir, project, r.Managed), argv, argvEffort)
	}
	r.mu.Lock()
	if _, ok := r.bySession[sessionID]; !ok {
		r.sessOrder = append(r.sessOrder, sessionID)
	}
	r.bySession[sessionID] = sessionHit{at: now, config: config}
	if len(r.sessOrder) > 64 {
		delete(r.bySession, r.sessOrder[0])
		r.sessOrder = r.sessOrder[1:]
	}
	r.mu.Unlock()
	return config, nil
}

func (r *ModelReader) process(pid int) *Process {
	r.mu.Lock()
	e, ok := r.byPid[pid]
	if !ok {
		e = &pidEntry{done: make(chan struct{})}
		r.byPid[pid] = e
		r.pidOrder = append(r.pidOrder, pid)
		if len(r.pidOrder) > 64 {
			delete(r.byPid, r.pidOrder[0])
			r.pidOrder = r.pidOrder[1:]
		}
		r.mu.Unlock()
		func() {
			defer close(e.done)
			defer func() { _ = recover() }() // the TypeScript's catch(() => null)
			if r.ReadProc != nil {
				e.proc = r.ReadProc(pid)
			}
		}()
	} else {
		r.mu.Unlock()
	}
	<-e.done
	return e.proc
}
