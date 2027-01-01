package herdr

// The models a coding agent can be started on (`--model`) on this computer,
// for a board's Model list and a new chat's model and thinking pickers
// (electron/herdr/agent-models.ts and GET /api/herdr/models):
//
//	claude  Claude Code's `/model` aliases
//	codex   the models Codex's own catalog lists ($CODEX_HOME/models_cache.json)
//	pi      `pi --list-models`: provider/model for every provider pi can use
//	omp     `omp models --json`
//	agy     `agy models`
//	grok    Grok Build's catalog (~/.grok/models_cache.json)
//
// Any other agent has no list, and the field stays free text.

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/winpath"
)

// AgentModel is AgentModel: what `--model` takes, the model's own name
// where it is nicer than its id, the group it is listed under (pi's
// provider), what its catalog says of it, and the thinking levels it takes
// where they are its own (HasEfforts; none is a model that doesn't think)
// with the one it starts on. "" is undefined.
type AgentModel struct {
	ID, Label, Group, Description string
	Efforts                       []string
	HasEfforts                    bool
	DefaultEffort                 string
}

// JS is the model as the route answers it.
func (m AgentModel) JS() *jsonx.Object {
	o := obj("id", m.ID)
	if m.Label != "" {
		o.Set("label", m.Label)
	}
	if m.Group != "" {
		o.Set("group", m.Group)
	}
	if m.Description != "" {
		o.Set("description", m.Description)
	}
	if m.HasEfforts {
		o.Set("efforts", anyStrings(m.Efforts))
	}
	if m.DefaultEffort != "" {
		o.Set("defaultEffort", m.DefaultEffort)
	}
	return o
}

func anyStrings(l []string) []any {
	out := make([]any, len(l))
	for i, s := range l {
		out[i] = s
	}
	return out
}

func jsStrings(v any) []string {
	out := []string{}
	for _, x := range asAnyList(v) {
		if s, ok := x.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

// agentLaunchSpec is LAUNCH: the levels an agent takes and the arguments
// that start it on a model and a level ({model}, {effort}).
type agentLaunchSpec struct {
	efforts, model, effort []string
}

var agentLaunches = map[string]agentLaunchSpec{
	"claude":    {[]string{"low", "medium", "high", "xhigh", "max"}, []string{"--model", "{model}"}, []string{"--effort", "{effort}"}},
	"codex":     {[]string{"low", "medium", "high", "xhigh"}, []string{"-m", "{model}"}, []string{"-c", "model_reasoning_effort={effort}"}},
	"pi":        {[]string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}, []string{"--model", "{model}"}, []string{"--thinking", "{effort}"}},
	"omp":       {[]string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}, []string{"--model", "{model}"}, []string{"--thinking", "{effort}"}},
	"agy":       {[]string{"low", "medium", "high", "xhigh", "max"}, []string{"--model", "{model}"}, []string{"--effort", "{effort}"}},
	"grok":      {[]string{"low", "medium", "high", "xhigh"}, []string{"-m", "{model}"}, []string{"--reasoning-effort", "{effort}"}},
	"codebuddy": {[]string{"low", "medium", "high", "xhigh", "max"}, []string{"--model", "{model}"}, []string{"--effort", "{effort}"}},
}

// effortOrder is EFFORT_ORDER: thinking levels from least to most.
var effortOrder = []string{"off", "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}

// OrderEfforts is orderEfforts: levels as a picker lists them, least first
// (Grok's catalog lists them the other way).
func OrderEfforts(levels []string) []string {
	rank := func(l string) int {
		if i := slices.Index(effortOrder, l); i >= 0 {
			return i
		}
		return len(effortOrder)
	}
	out := slices.Clone(levels)
	slices.SortStableFunc(out, func(a, b string) int { return rank(a) - rank(b) })
	return out
}

var claudeModels = []AgentModel{
	{ID: "opus", Label: "Opus"},
	{ID: "sonnet", Label: "Sonnet"},
	{ID: "haiku", Label: "Haiku"},
	{ID: "fable", Label: "Fable"},
	{ID: "opusplan", Label: "Opus Plan Mode"},
	{ID: "opus[1m]", Label: "Opus (1M context)"},
	{ID: "sonnet[1m]", Label: "Sonnet (1M context)"},
}

// CodexCatalogModels is codexCatalogModels: the models Codex shows in its
// own picker, in its order.
func CodexCatalogModels(text []byte) []AgentModel {
	out := []AgentModel{}
	v, err := jsonx.Parse(text)
	if err != nil {
		return out
	}
	for _, m := range asAnyList(ccGet(v, "models")) {
		o := objOf(m)
		if o == nil {
			continue
		}
		slug, _ := o.Val("slug").(string)
		vis, hasVis := o.Get("visibility")
		if slug == "" || (hasVis && vis != "list") {
			continue
		}
		label := ""
		if name, ok := o.Val("display_name").(string); ok && name != slug {
			label = name
		}
		m := AgentModel{ID: slug, Label: label}
		m.Description, _ = o.Val("description").(string)
		if levels, ok := o.Val("supported_reasoning_levels").([]any); ok {
			m.HasEfforts, m.Efforts = true, []string{}
			for _, l := range levels {
				if e, ok := ccGet(l, "effort").(string); ok && e != "" {
					m.Efforts = append(m.Efforts, e)
				}
			}
		}
		m.DefaultEffort, _ = o.Val("default_reasoning_level").(string)
		out = append(out, m)
	}
	return out
}

// PiListedModels is piListedModels: `pi --list-models`' table, a header
// then `provider  model  context …` rows.
func PiListedModels(text string) []AgentModel {
	out := []AgentModel{}
	seen := map[string]bool{}
	// The header names the columns; "thinking" no is a model that takes no level.
	thinking := -1
	for _, line := range strings.Split(text, "\n") {
		f := strings.FieldsFunc(strings.TrimSuffix(line, "\r"), jsonx.IsJSSpace)
		if len(f) >= 2 && f[0] == "provider" && f[1] == "model" {
			thinking = slices.Index(f, "thinking")
			continue
		}
		if len(f) < 2 {
			continue
		}
		id := f[0] + "/" + f[1]
		if seen[id] {
			continue
		}
		seen[id] = true
		m := AgentModel{ID: id, Label: f[1], Group: f[0]}
		if thinking > 1 && thinking < len(f) && f[thinking] == "no" {
			m.HasEfforts, m.Efforts = true, []string{}
		}
		out = append(out, m)
	}
	return out
}

var piExtendedThinkingLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

type piEffortCacheEntry struct {
	mtime   int64
	size    int64
	efforts map[string][]string
}

var (
	piEffortCacheMu sync.Mutex
	piEffortCache   = map[string]piEffortCacheEntry{}
)

func piSupportedThinkingLevels(reasoning bool, tmap map[string]any, hasMap bool) []string {
	if !reasoning {
		return []string{}
	}
	out := make([]string, 0, len(piExtendedThinkingLevels))
	for _, lv := range piExtendedThinkingLevels {
		if hasMap {
			val, exists := tmap[lv]
			if exists && val == nil {
				continue
			}
			if (lv == "xhigh" || lv == "max") && (!exists || val == nil) {
				continue
			}
		} else if lv == "xhigh" || lv == "max" {
			continue
		}
		out = append(out, lv)
	}
	return out
}

func readPiEffortFile(file string, nestedProviders bool) map[string][]string {
	fi, err := os.Stat(file)
	if err != nil {
		return nil
	}
	mt, sz := fi.ModTime().UnixNano(), fi.Size()
	piEffortCacheMu.Lock()
	if hit, ok := piEffortCache[file]; ok && hit.mtime == mt && hit.size == sz {
		piEffortCacheMu.Unlock()
		return hit.efforts
	}
	piEffortCacheMu.Unlock()

	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var root map[string]any
	if err := json.Unmarshal(b, &root); err != nil || root == nil {
		return nil
	}
	providers := root
	if nestedProviders {
		p, _ := root["providers"].(map[string]any)
		providers = p
	}
	out := map[string][]string{}
	for prov, raw := range providers {
		pObj, _ := raw.(map[string]any)
		if pObj == nil {
			continue
		}
		list, _ := pObj["models"].([]any)
		for _, item := range list {
			mObj, _ := item.(map[string]any)
			if mObj == nil {
				continue
			}
			id, _ := mObj["id"].(string)
			reasoning, hasReasoning := mObj["reasoning"].(bool)
			if id == "" || !hasReasoning {
				continue
			}
			tmap, hasMap := mObj["thinkingLevelMap"].(map[string]any)
			out[strings.ToLower(prov+"/"+id)] = piSupportedThinkingLevels(reasoning, tmap, hasMap)
		}
		if overrides, _ := pObj["modelOverrides"].(map[string]any); overrides != nil {
			for id, ovRaw := range overrides {
				ov, _ := ovRaw.(map[string]any)
				if id == "" || ov == nil {
					continue
				}
				tmap, hasMap := ov["thinkingLevelMap"].(map[string]any)
				reasoning, hasReasoning := ov["reasoning"].(bool)
				if !hasReasoning && !hasMap {
					continue
				}
				if !hasReasoning {
					reasoning = true
				}
				out[strings.ToLower(prov+"/"+id)] = piSupportedThinkingLevels(reasoning, tmap, hasMap)
			}
		}
	}
	piEffortCacheMu.Lock()
	if len(piEffortCache) > 32 {
		clear(piEffortCache)
	}
	piEffortCache[file] = piEffortCacheEntry{mtime: mt, size: sz, efforts: out}
	piEffortCacheMu.Unlock()
	return out
}

// EnrichPiModelEfforts overlays per-model supported thinking levels from pi's
// models-store.json and models.json (honoring thinkingLevelMap null exclusions,
// Discord: Taichi94) onto models listed by `pi --list-models`.
func EnrichPiModelEfforts(models []AgentModel, roots AgentConfigRoots) []AgentModel {
	if len(models) == 0 {
		return models
	}
	home := roots.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	agentDir := jsonx.TrimJS(roots.Env["PI_CODING_AGENT_DIR"])
	if agentDir != "" {
		agentDir = expandConfigHome(agentDir, home)
	} else if home != "" {
		agentDir = filepath.Join(home, ".pi", "agent")
	}
	if agentDir == "" {
		return models
	}
	storeMap := readPiEffortFile(filepath.Join(agentDir, "models-store.json"), false)
	customMap := readPiEffortFile(filepath.Join(agentDir, "models.json"), true)
	if len(storeMap) == 0 && len(customMap) == 0 {
		return models
	}
	var out []AgentModel
	for i, m := range models {
		key := strings.ToLower(m.ID)
		eff, ok := customMap[key]
		if !ok {
			eff, ok = storeMap[key]
		}
		if !ok {
			continue
		}
		if out == nil {
			out = make([]AgentModel, len(models))
			copy(out, models)
		}
		out[i].HasEfforts = true
		out[i].Efforts = eff
	}
	if out == nil {
		return models
	}
	return out
}

// OmpListedModels is ompListedModels: `omp models --json`, each chat model
// by the selector `--model` takes.
func OmpListedModels(text string) []AgentModel {
	out := []AgentModel{}
	if i := strings.IndexByte(text, '{'); i > 0 {
		text = text[i:]
	}
	v, err := jsonx.Parse([]byte(text))
	if err != nil {
		return out
	}
	seen := map[string]bool{}
	for _, m := range asAnyList(ccGet(v, "models")) {
		o := objOf(m)
		if o == nil {
			continue
		}
		if k, has := o.Get("kind"); has && k != "chat" {
			continue
		}
		id, _ := o.Val("selector").(string)
		if id == "" {
			id, _ = o.Val("id").(string)
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		am := AgentModel{ID: id}
		if name, _ := o.Val("name").(string); name != id {
			am.Label = name
		}
		am.Group, _ = o.Val("provider").(string)
		if o.Val("reasoning") == false {
			am.HasEfforts, am.Efforts = true, []string{}
		} else if l, ok := o.Val("thinking").([]any); ok {
			am.HasEfforts, am.Efforts = true, jsStrings(l)
		}
		out = append(out, am)
	}
	return out
}

// AgyListedModels is agyListedModels: `agy models`, "Fetching…" then an
// `id<TAB>name` line each.
func AgyListedModels(text string) []AgentModel {
	out := []AgentModel{}
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		tab := strings.IndexByte(line, '\t')
		if tab <= 0 {
			continue
		}
		id := strings.TrimFunc(line[:tab], jsonx.IsJSSpace)
		label := strings.TrimFunc(line[tab+1:], jsonx.IsJSSpace)
		if id == "" || strings.IndexFunc(id, jsonx.IsJSSpace) >= 0 || seen[id] {
			continue
		}
		seen[id] = true
		m := AgentModel{ID: id}
		if label != id {
			m.Label = label
		}
		out = append(out, m)
	}
	return out
}

// codeBuddyModelsRe is where CodeBuddy Code's help names the models this
// login (or its models.json) has: `--model <model>  Model for the current
// session. Please provide the model ID. Currently supported: (a, b)`.
var codeBuddyModelsRe = lazyre.New(`(?s)\s--model <[^>]*>.*?Currently supported:\s*\(([^)]*)\)`)

// CodeBuddyListedModels are the models `codebuddy --help` names; none when
// nobody is signed in.
func CodeBuddyListedModels(text string) []AgentModel {
	out := []AgentModel{}
	m := codeBuddyModelsRe.FindStringSubmatch(text)
	if m == nil || strings.Contains(m[0][:len(m[0])-len(m[1])], "\n  -") {
		return out
	}
	seen := map[string]bool{}
	for _, id := range strings.Split(m[1], ",") {
		id = strings.TrimSpace(id)
		if id == "" || strings.ContainsAny(id, " \t\r\n") || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, AgentModel{ID: id})
	}
	return out
}

// GrokCatalogModels is grokCatalogModels: Grok Build's catalog, its models
// (not the hidden ones) with their own reasoning levels.
func GrokCatalogModels(text []byte) []AgentModel {
	out := []AgentModel{}
	v, err := jsonx.Parse(text)
	if err != nil {
		return out
	}
	models := objOf(ccGet(v, "models"))
	if models == nil {
		return out
	}
	for _, key := range models.Keys() {
		info := objOf(ccGet(models.Val(key), "info"))
		if info == nil || info.Val("hidden") == true {
			continue
		}
		id, _ := info.Val("id").(string)
		if id == "" {
			id = key
		}
		m := AgentModel{ID: id}
		if name, _ := info.Val("name").(string); name != id {
			m.Label = name
		}
		m.Description, _ = info.Val("description").(string)
		levels := asAnyList(info.Val("reasoning_efforts"))
		switch {
		case info.Val("supports_reasoning_effort") == false:
			m.HasEfforts, m.Efforts = true, []string{}
		case len(levels) > 0:
			m.HasEfforts, m.Efforts = true, []string{}
			for _, l := range levels {
				e, _ := ccGet(l, "value").(string)
				if e == "" {
					e, _ = ccGet(l, "id").(string)
				}
				if e != "" {
					m.Efforts = append(m.Efforts, e)
				}
				if ccGet(l, "default") == true && m.DefaultEffort == "" {
					m.DefaultEffort, _ = ccGet(l, "value").(string)
				}
			}
			m.Efforts = OrderEfforts(m.Efforts)
		}
		if m.DefaultEffort == "" {
			m.DefaultEffort, _ = info.Val("reasoning_effort").(string)
		}
		if len(m.Efforts) == 0 {
			m.DefaultEffort = ""
		}
		out = append(out, m)
	}
	return out
}

// grokHomeDir is grokHomeDir(): $GROK_HOME, else ~/.grok.
func grokHomeDir(env map[string]string, home string) string {
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if raw := jsonx.TrimJS(env["GROK_HOME"]); raw != "" {
		return expandConfigHome(raw, home)
	}
	return filepath.Join(home, ".grok")
}

// grokCatalogPath is grokCatalogPath(): $GROK_HOME/models_cache.json, else ~/.grok/models_cache.json.
func grokCatalogPath(r AgentConfigRoots) string {
	return filepath.Join(grokHomeDir(r.Env, rootsHome(r)), "models_cache.json")
}

// grokConfigPath is grokConfigPath(): $GROK_HOME/config.toml, else ~/.grok/config.toml.
func grokConfigPath(r AgentConfigRoots) string {
	return filepath.Join(grokHomeDir(r.Env, rootsHome(r)), "config.toml")
}

const piModelsTTL = 5 * time.Minute

type cachedModels struct {
	at     time.Time
	models []AgentModel
}

type piModelsRun struct {
	done   chan struct{}
	models []AgentModel
}

// How long an agent's own list may take, and how long an answer waits for
// the first one: the clients give up at 30 s and ask again while it loads.
const (
	listTimeout = 45 * time.Second
	listWait    = 25 * time.Second
)

// modelsState is GET /api/herdr/models' cache of what the agents' own
// commands list and, for tests, what it runs and reads.
type modelsState struct {
	mu         sync.Mutex
	cached     map[string]cachedModels
	inflight   map[string]*piModelsRun
	failed     map[string]time.Time    // when a list last came back empty
	problems   map[string]*listProblem // and why
	diskLoaded bool
	// cachePath overrides <DataDir>/herdr/agent-models-cache.json in tests.
	cachePath func() string
	// listPi runs `pi --list-models` and list any other command (nil: the
	// real ones); codexCatalog is codexCatalogPath() and grokCatalog
	// grokCatalogPath() (nil: the real ones).
	listPi       func() (string, error)
	list         func(name string, args ...string) (string, error)
	codexCatalog func() string
	grokCatalog  func() string
	grokConfig   func() string
	// roots is where agents' configs are read for `current` (nil: this
	// server's environment and home).
	roots func(cwd string) AgentConfigRoots

	// wslFolder is workspaces.WslFolderHere and listWsl runWslListCommand
	// (nil: the real ones).
	wslFolder func(posix string) string
	listWsl   func(distro, name string, args ...string) (string, error)
}

type modelsDiskModel struct {
	ID            string    `json:"id"`
	Label         string    `json:"label,omitempty"`
	Group         string    `json:"group,omitempty"`
	Description   string    `json:"description,omitempty"`
	Efforts       *[]string `json:"efforts,omitempty"`
	DefaultEffort string    `json:"defaultEffort,omitempty"`
}

type modelsDiskEntry struct {
	At     int64             `json:"at"`
	Models []modelsDiskModel `json:"models"`
}

type modelsDiskFile struct {
	Version int                        `json:"version"`
	Entries map[string]modelsDiskEntry `json:"entries"`
}

func withEnvVar(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if ok && (k == key || (runtime.GOOS == "windows" && strings.EqualFold(k, key))) {
			if !replaced {
				out = append(out, key+"="+value)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, key+"="+value)
	}
	return out
}

func resolveOnPath(name, pathVal string) string {
	if filepath.IsAbs(name) {
		return name
	}
	for _, dir := range filepath.SplitList(pathVal) {
		if dir == "" {
			continue
		}
		cand := filepath.Join(dir, name)
		if runtime.GOOS == "windows" {
			for _, ext := range []string{".cmd", ".exe", ".bat", ""} {
				if fi, err := os.Stat(cand + ext); err == nil && !fi.IsDir() {
					return cand + ext
				}
			}
		} else if fi, err := os.Stat(cand); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return cand
		}
	}
	return name
}

func runListCommand(name string, args ...string) (string, error) {
	if name == "opencode" { // models [folder]
		dir, _ := os.UserHomeDir()
		if len(args) > 1 {
			dir = args[1]
		}
		return opencodeList(func(a ...string) (string, error) { return runAgentCommand(dir, name, a...) }, dir)
	}
	return runAgentCommand("", name, args...)
}

// agentLoginEnv is the login shell's environment (SetAgentLoginEnv).
var agentLoginEnv atomic.Pointer[func(context.Context) []string]

// SetAgentLoginEnv gives the agents' own lists the environment of the user's
// login shell (LoginEnv), for an agent whose folder only that knows.
func SetAgentLoginEnv(env func(context.Context) []string) { agentLoginEnv.Store(&env) }

// runAgentCommand runs an agent's own command as this user's terminal would,
// in dir ("": this server's folder). One that isn't in the folders every
// server looks in, or whose interpreter isn't, is looked for on the login
// shell's PATH: a server started by systemd or launchd has none of
// ~/.zshrc's (Discord: jym).
//
// OpenCode is looked for on the login shell's PATH first. A computer can have
// two of it (npm's latest is still 1.x, its own installer's is 2.x and only
// ~/.bashrc puts that in front), and 1.x can't open the database 2.x keeps:
// the terminal's sessions had no models to choose (X: @elespitter).
func runAgentCommand(dir, name string, args ...string) (string, error) {
	loginPath := func() string {
		env := agentLoginEnv.Load()
		if env == nil || runtime.GOOS == "windows" {
			return ""
		}
		return envValue((*env)(context.Background()), "PATH")
	}
	if name == "opencode" {
		return runAgentOnPath(loginPath(), "", dir, name, args...)
	}
	out, err := runAgentOnPath("", "", dir, name, args...)
	var exit *exec.ExitError
	missing := errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) ||
		errors.As(err, &exit) && exit.ExitCode() == 127
	if !missing {
		return out, err
	}
	more := loginPath()
	if more == "" {
		return out, err
	}
	return runAgentOnPath("", more, dir, name, args...)
}

// runAgentOnPath is runAgentCommand with the folders of first before PATH's
// and those of more behind them.
func runAgentOnPath(first, more, dir, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), listTimeout)
	defer cancel()
	home, _ := os.UserHomeDir()
	host := acpsession.Host{GOOS: runtime.GOOS, Home: home, Getenv: os.Getenv, Environ: os.Environ, FreshPath: winpath.Now}
	pathKey, pathVal := host.AugmentedAcpPath()
	if first != "" {
		pathVal = first + string(os.PathListSeparator) + pathVal
	}
	if more != "" {
		pathVal += string(os.PathListSeparator) + more
	}
	bin := name
	env := withEnvVar(os.Environ(), pathKey, pathVal)
	stdin := ""
	switch name {
	case "agy":
		if resolved := host.ResolveAgyCliPath(pathVal, map[string]string{"AGY_BIN": os.Getenv("AGY_BIN")}); resolved != "" {
			bin = resolved
		}
		// Avoid spawning agy's background auto-updater (and console flash on Windows).
		env = withEnvVar(env, "AGY_CLI_DISABLE_AUTO_UPDATE", "true")
	case "claude":
		if bin = host.FindUserClaudeCli(pathVal); bin == "" {
			return "", exec.ErrNotFound
		}
		if ext := strings.ToLower(filepath.Ext(bin)); ext == ".js" || ext == ".mjs" || ext == ".cjs" {
			bin, args = resolveOnPath("node", pathVal), append([]string{bin}, args...)
		}
		env = withEnvVar(env, "DISABLE_AUTOUPDATER", "1")
		stdin = claudeListRequest
	default:
		bin = resolveOnPath(name, pathVal)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	cmd.Dir = dir
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
		cmd.Dir = home // no project's settings
	}
	cmd.WaitDelay = 2 * time.Second
	worktreeProcAttr(cmd)
	out, err := cmd.Output()
	if len(out) > 8<<20 {
		out = out[:8<<20]
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return string(out), err
}

// codexCatalogPath is codexCatalogPath(): model_catalog_json from Codex config.toml
// when configured, else $CODEX_HOME/models_cache.json.
func codexCatalogPath() string {
	paths := CodexCatalogPaths(liveConfigRoots(""))
	if len(paths) > 1 {
		if _, err := os.Stat(paths[0]); err == nil {
			return paths[0]
		}
		if _, err := os.Stat(paths[1]); err == nil {
			return paths[1]
		}
	}
	return paths[0]
}

func (s *Service) modelsCachePathLocked() string {
	if s.models.cachePath != nil {
		return s.models.cachePath()
	}
	if s.DataDir == "" {
		return ""
	}
	return filepath.Join(s.DataDir, "herdr", "agent-models-cache.json")
}

func (s *Service) loadModelsDiskCacheLocked() {
	m := &s.models
	if m.diskLoaded {
		return
	}
	m.diskLoaded = true
	p := s.modelsCachePathLocked()
	if p == "" {
		return
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var f modelsDiskFile
	if err := json.Unmarshal(b, &f); err != nil || len(f.Entries) == 0 {
		return
	}
	if m.cached == nil {
		m.cached = map[string]cachedModels{}
	}
	for k, e := range f.Entries {
		if len(e.Models) == 0 {
			continue
		}
		if _, exists := m.cached[k]; exists {
			continue
		}
		list := make([]AgentModel, 0, len(e.Models))
		for _, dm := range e.Models {
			if dm.ID == "" {
				continue
			}
			am := AgentModel{
				ID:            dm.ID,
				Label:         dm.Label,
				Group:         dm.Group,
				Description:   dm.Description,
				DefaultEffort: dm.DefaultEffort,
			}
			if dm.Efforts != nil {
				am.HasEfforts = true
				am.Efforts = append([]string{}, (*dm.Efforts)...)
			}
			list = append(list, am)
		}
		if len(list) > 0 {
			m.cached[k] = cachedModels{at: time.UnixMilli(e.At), models: list}
		}
	}
}

func saveModelsDiskCache(p string, entries map[string]cachedModels) {
	if p == "" || len(entries) == 0 {
		return
	}
	f := modelsDiskFile{Version: 1, Entries: make(map[string]modelsDiskEntry, len(entries))}
	for k, v := range entries {
		if len(v.models) == 0 {
			continue
		}
		list := make([]modelsDiskModel, 0, len(v.models))
		for _, am := range v.models {
			dm := modelsDiskModel{
				ID:            am.ID,
				Label:         am.Label,
				Group:         am.Group,
				Description:   am.Description,
				DefaultEffort: am.DefaultEffort,
			}
			if am.HasEfforts {
				eff := make([]string, len(am.Efforts))
				copy(eff, am.Efforts)
				dm.Efforts = &eff
			}
			list = append(list, dm)
		}
		f.Entries[k] = modelsDiskEntry{At: v.at.UnixMilli(), Models: list}
	}
	b, err := json.Marshal(f)
	if err != nil {
		return
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, "agent-models-*.tmp")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	if err := os.Rename(tmpPath, p); err != nil {
		_ = os.Remove(tmpPath)
	}
}

func (s *Service) startModelsRefreshLocked(wsl, key string, parse func(string) []AgentModel, name string, args []string) *piModelsRun {
	m := &s.models
	key = wslListKey(wsl, key)
	if run := m.inflight[key]; run != nil {
		return run
	}
	run := &piModelsRun{done: make(chan struct{})}
	if m.inflight == nil {
		m.inflight = map[string]*piModelsRun{}
	}
	m.inflight[key] = run
	listFn := m.list
	listPiFn := m.listPi
	listWslFn := m.listWsl
	if listWslFn == nil {
		listWslFn = runWslListCommand
	}
	argsCopy := append([]string{}, args...)
	go func() {
		var out string
		var err error
		if wsl != "" {
			out, err = listWslFn(wsl, name, argsCopy...)
		} else if name == "pi" && listPiFn != nil {
			out, err = listPiFn()
		} else if listFn != nil {
			out, err = listFn(name, argsCopy...)
		} else {
			out, err = runListCommand(name, argsCopy...)
		}
		var parsed []AgentModel
		if err != nil && out == "" {
			parsed = []AgentModel{}
		} else {
			parsed = parse(out)
		}
		run.models = parsed
		var toSave map[string]cachedModels
		cachePath := ""
		m.mu.Lock()
		if m.inflight[key] == run {
			delete(m.inflight, key)
		}
		if len(parsed) > 0 {
			if m.cached == nil {
				m.cached = map[string]cachedModels{}
			}
			for k, v := range m.cached {
				if opencodeProjectList(k) && s.clock().Sub(v.at) >= piModelsTTL {
					delete(m.cached, k)
				}
			}
			m.cached[key] = cachedModels{at: s.clock(), models: parsed}
			delete(m.failed, key)
			delete(m.problems, key)
			if cachePath = s.modelsCachePathLocked(); cachePath != "" && !opencodeProjectList(key) {
				toSave = make(map[string]cachedModels, len(m.cached))
				for k, v := range m.cached {
					if !opencodeProjectList(k) {
						toSave[k] = v
					}
				}
			}
		} else {
			if m.failed == nil {
				m.failed = map[string]time.Time{}
			}
			m.failed[key] = s.clock()
			if m.problems == nil {
				m.problems = map[string]*listProblem{}
			}
			m.problems[key] = listProblemOf(name, argsCopy, out, err)
		}
		m.mu.Unlock()
		close(run.done)
		if toSave != nil {
			saveModelsDiskCache(cachePath, toSave)
		}
	}()
	return run
}

// listedModels is listedModels(): what an agent's own command lists, kept
// 5 minutes in memory and persisted on disk across restarts. Stale entries
// return immediately while refreshing in the background (stale-while-revalidate),
// and failed refreshes keep the last good list. When fast is true on a cold
// miss (nothing in memory or on disk yet), the fetch starts in the background
// and loading=true is returned immediately so callers can render `current`
// without blocking on slow CLIs like `agy models`; one that takes longer than
// listWait is still loading too. wsl is the distro whose agent is asked, ""
// for this computer's.
func (s *Service) listedModels(wsl string, parse func(string) []AgentModel, fast bool, name string, args ...string) ([]AgentModel, bool) {
	m := &s.models
	key := strings.Join(append([]string{name}, args...), " ")
	m.mu.Lock()
	s.loadModelsDiskCacheLocked()
	if entry, ok := m.cached[wslListKey(wsl, key)]; ok && len(entry.models) > 0 {
		if s.clock().Sub(entry.at) >= piModelsTTL {
			s.startModelsRefreshLocked(wsl, key, parse, name, args)
		}
		models := entry.models
		m.mu.Unlock()
		return models, false
	}
	run := s.startModelsRefreshLocked(wsl, key, parse, name, args)
	m.mu.Unlock()
	if fast {
		return []AgentModel{}, true
	}
	select {
	case <-run.done:
		return run.models, false
	case <-time.After(listWait):
		return []AgentModel{}, true
	}
}

// piModels is piModels(): pi's list, kept 5 minutes.
func (s *Service) piModels() []AgentModel {
	models, _ := s.listedModels("", PiListedModels, false, "pi", "--list-models")
	return models
}

// WarmAgentModels starts non-blocking background refreshes for installed
// CLI-listed agents (claude, agy, omp, pi) whose catalog cache is missing or stale.
func (s *Service) WarmAgentModels(installed []string) {
	for _, agent := range installed {
		switch agent {
		case "claude":
			_, _ = s.claudeListed("", true)
		case "agy":
			_, _ = s.listedModels("", AgyListedModels, true, "agy", "models")
		case "omp":
			_, _ = s.listedModels("", OmpListedModels, true, "omp", "models", "--json")
		case "pi":
			_, _ = s.listedModels("", PiListedModels, true, "pi", "--list-models")
		}
	}
}

// agentModels is AgentModels with optional non-blocking cold fast path and
// config roots (so Codex honors project/user model_catalog_json).
func (s *Service) agentModels(agent string, roots AgentConfigRoots, fast bool) ([]AgentModel, bool) {
	switch agent {
	case "claude":
		listed, loading := s.claudeListed(roots.Wsl, fast)
		return ClaudeModels(roots, listed), loading
	case "codex":
		if s.models.codexCatalog != nil {
			b, err := os.ReadFile(s.models.codexCatalog())
			if err != nil {
				return []AgentModel{}, false
			}
			return CodexCatalogModels(b), false
		}
		for _, path := range CodexCatalogPaths(roots) {
			if b, err := os.ReadFile(path); err == nil {
				return CodexCatalogModels(b), false
			}
		}
		return []AgentModel{}, false
	case "pi":
		models, loading := s.listedModels(roots.Wsl, PiListedModels, fast, "pi", "--list-models")
		return EnrichPiModelEfforts(models, roots), loading
	case "omp":
		return s.listedModels(roots.Wsl, OmpListedModels, fast, "omp", "models", "--json")
	case "agy":
		return s.listedModels(roots.Wsl, AgyListedModels, fast, "agy", "models")
	case "opencode": // not warmed: asking starts OpenCode's service
		return s.listedModels(roots.Wsl, OpencodeListedModels, fast, "opencode", opencodeListArgs(roots)...)
	case "codebuddy": // no list of its own but the one in its help
		return s.listedModels(roots.Wsl, CodeBuddyListedModels, fast, "codebuddy", "--help")
	case "grok":
		catPath := grokCatalogPath(roots)
		cfgPath := grokConfigPath(roots)
		if s.models.grokCatalog != nil {
			catPath = s.models.grokCatalog()
			cfgPath = filepath.Join(filepath.Dir(catPath), "config.toml")
		}
		if s.models.grokConfig != nil {
			cfgPath = s.models.grokConfig()
		}
		var catalog []AgentModel
		if b, err := os.ReadFile(catPath); err == nil {
			catalog = GrokCatalogModels(b)
		}
		if b, err := os.ReadFile(cfgPath); err == nil {
			return GrokConfigModels(catalog, string(b)), false
		}
		if catalog == nil {
			return []AgentModel{}, false
		}
		return catalog, false
	}
	return []AgentModel{}, false
}

// AgentModels is agentModels: the models agent can start on here, empty
// when it has no list.
func (s *Service) AgentModels(agent string) []AgentModel {
	roots := liveConfigRoots("")
	if s.models.roots != nil {
		roots = s.models.roots("")
	}
	models, _ := s.agentModels(agent, roots, false)
	return models
}

func (s *Service) cachedListedModels(wsl, name string, args ...string) []AgentModel {
	if s == nil {
		return nil
	}
	key := wslListKey(wsl, strings.Join(append([]string{name}, args...), " "))
	m := &s.models
	m.mu.Lock()
	s.loadModelsDiskCacheLocked()
	entry := m.cached[key]
	m.mu.Unlock()
	return entry.models
}

func (s *Service) effortModels(agent string, roots AgentConfigRoots) []AgentModel {
	switch agent {
	case "claude":
		return ClaudeModels(roots, nil)
	case "codex":
		if s != nil && s.models.codexCatalog != nil {
			if b, err := os.ReadFile(s.models.codexCatalog()); err == nil {
				return CodexCatalogModels(b)
			}
			return nil
		}
		for _, path := range CodexCatalogPaths(roots) {
			if b, err := os.ReadFile(path); err == nil {
				return CodexCatalogModels(b)
			}
		}
		return nil
	case "pi":
		return EnrichPiModelEfforts(s.cachedListedModels(roots.Wsl, "pi", "--list-models"), roots)
	case "omp":
		return s.cachedListedModels(roots.Wsl, "omp", "models", "--json")
	case "agy":
		return s.cachedListedModels(roots.Wsl, "agy", "models")
	case "opencode":
		return s.cachedListedModels(roots.Wsl, "opencode", opencodeListArgs(roots)...)
	case "codebuddy":
		return s.cachedListedModels(roots.Wsl, "codebuddy", "--help")
	case "grok":
		catPath := grokCatalogPath(roots)
		cfgPath := grokConfigPath(roots)
		if s != nil && s.models.grokCatalog != nil {
			catPath = s.models.grokCatalog()
			cfgPath = filepath.Join(filepath.Dir(catPath), "config.toml")
		}
		if s != nil && s.models.grokConfig != nil {
			cfgPath = s.models.grokConfig()
		}
		var catalog []AgentModel
		if b, err := os.ReadFile(catPath); err == nil {
			catalog = GrokCatalogModels(b)
		}
		if b, err := os.ReadFile(cfgPath); err == nil {
			return GrokConfigModels(catalog, string(b))
		}
		return catalog
	}
	return nil
}

func findAgentModel(list []AgentModel, id string) *AgentModel {
	for i := range list {
		if list[i].ID == id {
			return &list[i]
		}
	}
	for i := range list {
		if strings.EqualFold(list[i].ID, id) {
			return &list[i]
		}
	}
	return nil
}

func modelFromArgs(args []string) string {
	for i, a := range args {
		if (a == "--model" || a == "-m") && i+1 < len(args) {
			return strings.TrimSpace(args[i+1])
		}
		if v, ok := strings.CutPrefix(a, "--model="); ok {
			return strings.TrimSpace(v)
		}
		if v, ok := strings.CutPrefix(a, "-m="); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func hasEffortArg(args []string) bool {
	for i, a := range args {
		if a == "--effort" || strings.HasPrefix(a, "--effort=") ||
			a == "--thinking" || strings.HasPrefix(a, "--thinking=") ||
			a == "--reasoning-effort" || strings.HasPrefix(a, "--reasoning-effort=") ||
			strings.HasPrefix(a, "model_reasoning_effort=") {
			return true
		}
		if a == "-c" && i+1 < len(args) && strings.HasPrefix(args[i+1], "model_reasoning_effort=") {
			return true
		}
	}
	return false
}

// effortLaunchArgs resolves CLI flags for reasoningEffort on agent (with
// optional model from args and cwd), validating against the resolved agent's
// and known model's supported effort levels so an unsupported level is omitted.
func (s *Service) effortLaunchArgs(agent, cwd, effort string, args []string) []string {
	if agent == "" {
		agent = "claude"
	}
	effort = strings.ToLower(strings.TrimSpace(effort))
	if effort == "" || hasEffortArg(args) {
		return nil
	}
	spec, ok := agentLaunches[agent]
	if agent != "opencode" && (!ok || len(spec.effort) == 0) {
		return nil
	}
	roots := s.modelRoots(cwd)
	list := s.effortModels(agent, roots)
	if agent == "opencode" {
		if spec, ok = opencodeLaunch(list); !ok || len(spec.effort) == 0 {
			return nil
		}
	}
	targetModel := modelFromArgs(args)
	if targetModel == "" {
		targetModel = AgentCurrentWithModels(agent, roots, list).Model
	}
	allowed := spec.efforts
	if targetModel != "" {
		if m := findAgentModel(list, targetModel); m != nil && m.HasEfforts {
			allowed = m.Efforts
		} else if agent == "pi" {
			enriched := EnrichPiModelEfforts([]AgentModel{{ID: targetModel}}, roots)
			if len(enriched) == 1 && enriched[0].HasEfforts {
				allowed = enriched[0].Efforts
			}
		}
	}
	if !slices.Contains(allowed, effort) {
		return nil
	}
	out := make([]string, len(spec.effort))
	for i, tpl := range spec.effort {
		out[i] = strings.ReplaceAll(tpl, "{effort}", effort)
	}
	return out
}

// agentLaunchJS is agentLaunch(): the route's answer, the models with the
// levels the agent takes and the arguments that start it on them; an agent
// with no launch can't be started on a pick.
func (s *Service) agentLaunchJS(agent, cwd, account string, fast bool) *jsonx.Object {
	roots := s.modelRoots(cwd)
	// Resolve only registered IDs on this host. A WSL workspace uses the
	// distro's own configuration, never a host-side account directory.
	if agent == "codex" && account != "" && roots.Wsl == "" && s.Runtime != nil {
		if x, ok := s.Runtime.Accounts.Get(account); ok && x.Agent == agent && x.Dir != "" {
			env := map[string]string{}
			maps.Copy(env, roots.Env)
			env["CODEX_HOME"] = x.Dir
			roots.Env = env
		}
	}
	list, loading := s.agentModels(agent, roots, fast)
	var problem *jsonx.Object
	if len(list) == 0 && !loading {
		problem = s.listProblem(agent, roots).JS()
	}
	models := make([]any, 0, len(list))
	for _, m := range list {
		models = append(models, m.JS())
	}
	cur := AgentCurrentWithModels(agent, roots, list).JS()
	l, ok := agentLaunches[agent]
	if agent == "opencode" {
		l, ok = opencodeLaunch(list)
	}
	if !ok {
		out := obj("models", models, "efforts", []any{})
		if cur != nil {
			out.Set("current", cur)
		}
		if loading {
			out.Set("loading", true)
		}
		if problem != nil {
			out.Set("problem", problem)
		}
		return out
	}
	launch := jsonx.NewObject()
	if l.model != nil {
		launch.Set("model", anyStrings(l.model))
	}
	if l.effort != nil {
		launch.Set("effort", anyStrings(l.effort))
	}
	out := obj("models", models, "efforts", anyStrings(l.efforts), "launch", launch)
	if agent == "opencode" && roots.Wsl == "" && opencodeSwitches(list) {
		out.Set("switch", true) // a running chat's can be changed too; older servers can't, nor can one inside WSL
	}
	if cur != nil {
		out.Set("current", cur)
	}
	if loading {
		out.Set("loading", true)
	}
	if problem != nil {
		out.Set("problem", problem)
	}
	return out
}

// agentModelsRoute is GET /api/herdr/models?agent=: the models an agent
// can start on here (the default agent's without one).
func (s *Service) agentModelsRoute(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, ok := paneQuery(r)
	if !ok {
		return httpx.ErrDefer
	}
	agent := q["agent"]
	if agent == "" {
		agent = s.defaultAgent(r.Context())
	}
	// `current` reads the chat's folder (cwd=, absolute) for its project
	// settings; one inside WSL has the distro's agent.
	fast := q["fast"] == "1" || q["fast"] == "true"
	out := s.agentLaunchJS(agent, q["cwd"], q["account"], fast)
	if s.DB != nil && SupportsPermissionMode(agent) {
		if s.skipPermissions(r.Context()) {
			out.Set("defaultPermissionMode", PermissionModeBypass)
		} else {
			out.Set("defaultPermissionMode", PermissionModeAsk)
		}
	}
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}
