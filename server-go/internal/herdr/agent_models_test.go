package herdr

import (
	"errors"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAgentModels(t *testing.T) {
	// Codex's catalog: the listed models, not the hidden ones.
	text := `{"models":[{"slug":"gpt-6.2-sol","display_name":"GPT-6.2-Sol","visibility":"list","description":"Fast.","default_reasoning_level":"low","supported_reasoning_levels":[{"effort":"low"},{"effort":"high"},null]},{"slug":"gpt-reserve","display_name":"GPT-Reserve","visibility":"hide"},{"slug":"gpt-6-luna","display_name":"gpt-6-luna","visibility":"list"},{"slug":"gpt-old"},7,null]}`
	if got := CodexCatalogModels([]byte(text)); !reflect.DeepEqual(got, []AgentModel{
		{ID: "gpt-6.2-sol", Label: "GPT-6.2-Sol", Description: "Fast.", Efforts: []string{"low", "high"}, HasEfforts: true, DefaultEffort: "low"},
		{ID: "gpt-6-luna"}, {ID: "gpt-old"},
	}) {
		t.Fatal(got)
	}
	if got := CodexCatalogModels([]byte("not json")); len(got) != 0 {
		t.Fatal(got)
	}
	if got := OrderEfforts([]string{"persistent", "high", "ultra", "low"}); !reflect.DeepEqual(got, []string{"low", "high", "ultra", "persistent"}) {
		t.Fatalf("OrderEfforts = %v", got)
	}
	// pi's table as provider/model.
	table := strings.Join([]string{
		"provider      model                 context  max-out  thinking  images",
		"anthropic     claude-opus-5-5       1M       128K     yes       yes",
		"openrouter    z-ai/glm-5            200K     64K      no        no\r",
		"anthropic     claude-opus-5-5       1M       128K     yes       yes",
		"",
	}, "\n")
	if got := PiListedModels(table); !reflect.DeepEqual(got, []AgentModel{
		{ID: "anthropic/claude-opus-5-5", Label: "claude-opus-5-5", Group: "anthropic"},
		{ID: "openrouter/z-ai/glm-5", Label: "z-ai/glm-5", Group: "openrouter", Efforts: []string{}, HasEfforts: true},
	}) {
		t.Fatal(got)
	}
	// omp's JSON by selector, chat models only.
	ompOut := `warming up
{"models":[{"provider":"magpie","kind":"chat","id":"agy-tui/opus","selector":"magpie/agy-tui/opus","name":"Opus","reasoning":true,"thinking":["low","high"]},{"provider":"magpie","kind":"chat","id":"orch","selector":"magpie/orch","name":"Orchestrator","reasoning":false,"thinking":[]},{"provider":"magpie","kind":"image","id":"img","selector":"magpie/img"}]}`
	if got := OmpListedModels(ompOut); !reflect.DeepEqual(got, []AgentModel{
		{ID: "magpie/agy-tui/opus", Label: "Opus", Group: "magpie", Efforts: []string{"low", "high"}, HasEfforts: true},
		{ID: "magpie/orch", Label: "Orchestrator", Group: "magpie", Efforts: []string{}, HasEfforts: true},
	}) {
		t.Fatal(got)
	}
	if got := OmpListedModels("nope"); len(got) != 0 {
		t.Fatal(got)
	}
	// agy's id<TAB>name lines.
	if got := AgyListedModels("Fetching available models...\ngemini-4-neon-high\tGemini 4 Neon (High)\nbad line\nx\tx\r\n"); !reflect.DeepEqual(got, []AgentModel{
		{ID: "gemini-4-neon-high", Label: "Gemini 4 Neon (High)"}, {ID: "x"},
	}) {
		t.Fatal(got)
	}
	// Grok Build's catalog in its order, levels least first, not the hidden ones.
	grok := `{"models":{"grok-4.7":{"info":{"id":"grok-4.7","name":"Grok 4.7","description":"Latest","supports_reasoning_effort":true,"reasoning_efforts":[{"value":"high","default":true},{"value":"low","default":false}]}},"hidden":{"info":{"id":"hidden","hidden":true}},"fast":{"info":{"id":"grok-fast","name":"grok-fast","supports_reasoning_effort":false}}}}`
	if got := GrokCatalogModels([]byte(grok)); !reflect.DeepEqual(got, []AgentModel{
		{ID: "grok-4.7", Label: "Grok 4.7", Description: "Latest", Efforts: []string{"low", "high"}, HasEfforts: true, DefaultEffort: "high"},
		{ID: "grok-fast", Efforts: []string{}, HasEfforts: true},
	}) {
		t.Fatal(got)
	}

	dir := t.TempDir()
	catalog := filepath.Join(dir, "models_cache.json")
	os.WriteFile(catalog, []byte(text), 0o644)
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}
	var runs atomic.Int32
	var answerMu sync.Mutex
	answer := ""
	s := &Service{DataDir: dir, now: clock}
	s.models.codexCatalog = func() string { return catalog }
	none := ""
	s.models.roots = func(cwd string) AgentConfigRoots {
		return AgentConfigRoots{Env: map[string]string{}, Home: filepath.Join(dir, "home"), Cwd: cwd, Managed: &none}
	}
	s.models.grokCatalog = func() string { return filepath.Join(dir, "no-grok.json") }
	s.models.list = func(name string, args ...string) (string, error) {
		switch name {
		case "agy":
			return "Fetching available models...\ngemini-4-neon-high\tGemini 4 Neon (High)\n", nil
		}
		return "", errors.New("spawn " + name + " ENOENT")
	}
	s.models.listPi = func() (string, error) {
		runs.Add(1)
		answerMu.Lock()
		a := answer
		answerMu.Unlock()
		if a == "" {
			return "", errors.New("spawn pi ENOENT")
		}
		return a, nil
	}
	get := func(q string) string {
		w := httptest.NewRecorder()
		if err := s.agentModelsRoute(w, httptest.NewRequest("GET", "/api/herdr/models"+q, nil), nil, false); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(w.Body.String())
	}
	for q, want := range map[string]string{
		"":                `{"models":[{"id":"opus","label":"Opus"},{"id":"sonnet","label":"Sonnet"},{"id":"haiku","label":"Haiku"},{"id":"fable","label":"Fable"},{"id":"opusplan","label":"Opus Plan Mode"},{"id":"opus[1m]","label":"Opus (1M context)"},{"id":"sonnet[1m]","label":"Sonnet (1M context)"}],"efforts":["low","medium","high","xhigh","max"],"launch":{"model":["--model","{model}"],"effort":["--effort","{effort}"]}}`,
		"?agent=codex":    `{"models":[{"id":"gpt-6.2-sol","label":"GPT-6.2-Sol","description":"Fast.","efforts":["low","high"],"defaultEffort":"low"},{"id":"gpt-6-luna"},{"id":"gpt-old"}],"efforts":["low","medium","high","xhigh"],"launch":{"model":["-m","{model}"],"effort":["-c","model_reasoning_effort={effort}"]}}`,
		"?agent=grok":     `{"models":[],"efforts":["low","medium","high","xhigh"],"launch":{"model":["-m","{model}"],"effort":["--reasoning-effort","{effort}"]}}`,
		"?agent=pi":       `{"models":[],"efforts":["off","minimal","low","medium","high","xhigh","max"],"launch":{"model":["--model","{model}"],"effort":["--thinking","{effort}"]},"problem":{"code":"failed","command":"pi --list-models","detail":"spawn pi ENOENT"}}`,
		"?agent=agy":      `{"models":[{"id":"gemini-4-neon-high","label":"Gemini 4 Neon (High)"}],"efforts":["low","medium","high","xhigh","max"],"launch":{"model":["--model","{model}"],"effort":["--effort","{effort}"]}}`,
		"?agent=omp":      `{"models":[],"efforts":["off","minimal","low","medium","high","xhigh","max"],"launch":{"model":["--model","{model}"],"effort":["--thinking","{effort}"]},"problem":{"code":"failed","command":"omp models --json","detail":"spawn omp ENOENT"}}`,
		"?agent=opencode": `{"models":[],"efforts":[],"problem":{"code":"failed","command":"opencode models","detail":"spawn opencode ENOENT"}}`,
	} {
		if got := get(q); got != want {
			t.Errorf("%q: %s", q, got)
		}
	}
	// A failed list isn't kept; a good one is, for 5 minutes, and refreshes in the background once stale.
	answerMu.Lock()
	answer = table
	answerMu.Unlock()
	want := `{"models":[{"id":"anthropic/claude-opus-5-5","label":"claude-opus-5-5","group":"anthropic"},{"id":"openrouter/z-ai/glm-5","label":"z-ai/glm-5","group":"openrouter","efforts":[]}],"efforts":["off","minimal","low","medium","high","xhigh","max"],"launch":{"model":["--model","{model}"],"effort":["--thinking","{effort}"]}}`
	if got := get("?agent=pi"); got != want || runs.Load() != 2 {
		t.Fatal(got, runs.Load())
	}
	get("?agent=pi")
	advance(4 * time.Minute)
	get("?agent=pi")
	if runs.Load() != 2 {
		t.Fatal(runs.Load())
	}
	advance(2 * time.Minute)
	if got := get("?agent=pi"); got != want {
		t.Fatalf("stale-while-revalidate returned unexpected body: %s", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	for runs.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if runs.Load() != 3 {
		t.Fatal(runs.Load())
	}
	s.models.codexCatalog = func() string { return filepath.Join(dir, "none.json") }
	if got := get("?agent=codex"); !strings.HasPrefix(got, `{"models":[],`) {
		t.Fatal(got)
	}

	src := readNodeSource(t, "agent-models.ts")
	for _, line := range []string{
		"{ id: 'opusplan', label: 'Opus Plan Mode' },",
		"{ id: 'sonnet[1m]', label: 'Sonnet (1M context)' },",
		"if (typeof o.slug !== 'string' || !o.slug || (o.visibility !== undefined && o.visibility !== 'list')) continue;",
		"...(levels ? { efforts: levels } : {}),",
		"out.push({ id, label: model, group: provider, ...(thinking > 1 && cols[thinking] === 'no' ? { efforts: [] } : {}) });",
		"const LIST_TTL_MS = 5 * 60_000;",
		"if (cmd === 'agy') return resolveAgyCliPath(pathVal) ?? cmd;",
		"AGY_CLI_DISABLE_AUTO_UPDATE: 'true'",
		"execFile(bin, args, { timeout: 20_000, maxBuffer: 8 << 20, windowsHide: true, shell: process.platform === 'win32', env }, (err, stdout) =>",
		"return listedModels('omp', ['models', '--json'], ompListedModels, listOpts);",
		"return listedModels('agy', ['models'], agyListedModels, listOpts);",
		"codex: { efforts: ['low', 'medium', 'high', 'xhigh'], model: ['-m', '{model}'], effort: ['-c', 'model_reasoning_effort={effort}'] },",
		"grok: { efforts: ['low', 'medium', 'high', 'xhigh'], model: ['-m', '{model}'], effort: ['--reasoning-effort', '{effort}'] },",
		"const EFFORT_ORDER = ['off', 'none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra', 'persistent'];",
	} {
		if !strings.Contains(src, line) {
			t.Errorf("agent-models.ts no longer has %q", line)
		}
	}
	// The folder's settings count, and what it starts on is in the answer.
	os.MkdirAll(filepath.Join(dir, "home", ".claude"), 0o755)
	os.WriteFile(filepath.Join(dir, "home", ".claude", "settings.json"), []byte(`{"model":"opus","effortLevel":"High"}`), 0o644)
	proj := filepath.Join(dir, "proj")
	os.MkdirAll(filepath.Join(proj, ".claude"), 0o755)
	os.WriteFile(filepath.Join(proj, ".claude", "settings.local.json"), []byte(`{"model":"sonnet"}`), 0o644)
	if got := get("?agent=claude"); !strings.HasSuffix(got, `"current":{"model":"opus","effort":"high"}}`) {
		t.Error(got)
	}
	if got := get("?agent=claude&cwd=" + url.QueryEscape(proj)); !strings.HasSuffix(got, `"current":{"model":"sonnet","effort":"high"}}`) {
		t.Error(got)
	}
	if got := get("?agent=claude&cwd=rel"); !strings.HasSuffix(got, `"current":{"model":"opus","effort":"high"}}`) {
		t.Error(got)
	}
	os.MkdirAll(filepath.Join(dir, "home", ".pi", "agent"), 0o755)
	os.WriteFile(filepath.Join(dir, "home", ".pi", "agent", "settings.json"), []byte(`{"defaultProvider":"magpie","defaultModel":"auto/gemini-4-neon","defaultThinkingLevel":"xhigh"}`), 0o644)
	os.MkdirAll(filepath.Join(proj, ".pi"), 0o755)
	os.WriteFile(filepath.Join(proj, ".pi", "settings.json"), []byte(`{"defaultModel":"auto/claude-opus-5-5","modelThinkingLevels":{"magpie/auto/claude-opus-5-5":"low"}}`), 0o644)
	if got := get("?agent=pi"); !strings.HasSuffix(got, `"current":{"model":"magpie/auto/gemini-4-neon","effort":"xhigh"}}`) {
		t.Error(got)
	}
	if got := get("?agent=pi&cwd=" + url.QueryEscape(proj)); !strings.HasSuffix(got, `"current":{"model":"magpie/auto/claude-opus-5-5","effort":"low"}}`) {
		t.Error(got)
	}
	os.MkdirAll(filepath.Join(dir, "home", ".omp", "agent"), 0o755)
	os.WriteFile(filepath.Join(dir, "home", ".omp", "agent", "config.yml"), []byte("modelRoles:\n  default: magpie/auto/gemini-4-neon\n"), 0o644)
	if got := get("?agent=omp"); !strings.Contains(got, `"current":{"model":"magpie/auto/gemini-4-neon","effort":"high"},"problem":{`) {
		t.Error(got)
	}
	os.MkdirAll(filepath.Join(dir, "home", ".gemini", "antigravity-cli"), 0o755)
	os.WriteFile(filepath.Join(dir, "home", ".gemini", "antigravity-cli", "settings.json"), []byte(`{"model":"Gemini 4 Neon (High)"}`), 0o644)
	if got := get("?agent=agy"); !strings.HasSuffix(got, `"current":{"model":"gemini-4-neon-high","effort":"high"}}`) {
		t.Error(got)
	}
	os.MkdirAll(filepath.Join(dir, "home", ".config", "opencode"), 0o755)
	os.WriteFile(filepath.Join(dir, "home", ".config", "opencode", "opencode.json"), []byte(`{"model":"magpie/auto/deepseek-v4.1-flash"}`), 0o644)
	if got := get("?agent=opencode"); !strings.HasSuffix(got, `"current":{"model":"magpie/auto/deepseek-v4.1-flash"},"problem":{"code":"failed","command":"opencode models","detail":"spawn opencode ENOENT"}}`) {
		t.Error(got)
	}
	for _, line := range []string{
		"...(current.model || current.effort ? { current } : {}),",
		"if (agent === 'codex') return codexCurrent(roots);",
		"if (agent === 'pi') return piCurrent(roots);",
		"if (agent === 'omp') return ompCurrent(roots);",
		"if (agent === 'agy') return agyCurrent(roots, models);",
		"if (agent === 'grok') return grokCurrent(roots, models);",
		"if (agent === 'opencode') return opencodeCurrent(roots);",
		"const agentDir = envDir ? expandHome(envDir, home) : path.join(home, '.pi', 'agent');",
		"const model = defaultProvider && defaultModel ? `${defaultProvider}/${defaultModel}` : undefined;",
		"const effort = (model ? modelThinkingLevels.get(model) : undefined) || defaultThinkingLevel || (model ? 'medium' : undefined);",
		"const prof = profile ? merged.get(`profiles.${profile}`) : undefined;",
		"const effort = (prof?.get('model_reasoning_effort') ?? top.get('model_reasoning_effort'))?.trim().toLowerCase() || undefined;",
		"const configDir = customDir ? expandHome(customDir, home) : path.join(home, '.claude');",
	} {
		if !strings.Contains(src, line) {
			t.Errorf("agent-models.ts no longer has %q", line)
		}
	}
	if idx := readNodeSource(t, "index.ts"); !strings.Contains(idx, "const fast = req.query.fast === '1' || req.query.fast === 'true';") ||
		!strings.Contains(idx, "const result = await agentLaunch(agent, { cwd, fast, cacheFile });") {
		t.Error("index.ts /api/herdr/models changed")
	}
}

func TestAgentModelsFastColdDiskCacheAndSWR(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	os.MkdirAll(filepath.Join(home, ".gemini", "antigravity-cli"), 0o755)
	os.WriteFile(filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"), []byte(`{"model":"Gemini 4 Neon (XHigh)"}`), 0o644)

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	var calls atomic.Int32
	gate := make(chan struct{})
	var replyMu sync.Mutex
	reply := "gemini-4-neon-xhigh\tGemini 4 Neon (XHigh)\ngemini-4-neon-high\tGemini 4 Neon (High)\n"
	none := ""
	makeSvc := func() *Service {
		s := &Service{DataDir: dir, now: clock}
		s.models.roots = func(cwd string) AgentConfigRoots {
			return AgentConfigRoots{Env: map[string]string{}, Home: home, Cwd: cwd, Managed: &none}
		}
		s.models.list = func(name string, args ...string) (string, error) {
			calls.Add(1)
			<-gate
			replyMu.Lock()
			out := reply
			replyMu.Unlock()
			if out == "" {
				return "", errors.New("network error")
			}
			return out, nil
		}
		return s
	}
	get := func(s *Service, q string) string {
		w := httptest.NewRecorder()
		if err := s.agentModelsRoute(w, httptest.NewRequest("GET", "/api/herdr/models"+q, nil), nil, false); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(w.Body.String())
	}

	// 1. Truly cold fast=1 returns immediately with current from settings.json and loading=true.
	s1 := makeSvc()
	fastGot := get(s1, "?agent=agy&fast=1")
	if !strings.Contains(fastGot, `"models":[]`) ||
		!strings.Contains(fastGot, `"current":{"model":"Gemini 4 Neon","effort":"xhigh"}`) ||
		!strings.Contains(fastGot, `"loading":true`) {
		t.Fatalf("cold fast=1: %s", fastGot)
	}

	// 2. Follow-up full call joins the same in-flight run (single-flight: calls stays 1).
	fullDone := make(chan string, 1)
	go func() { fullDone <- get(s1, "?agent=agy") }()
	time.Sleep(20 * time.Millisecond)
	close(gate)
	fullGot := <-fullDone
	if calls.Load() != 1 {
		t.Fatalf("expected single-flight calls=1, got %d", calls.Load())
	}
	if !strings.Contains(fullGot, `"id":"gemini-4-neon-xhigh"`) ||
		!strings.Contains(fullGot, `"current":{"model":"gemini-4-neon-xhigh","effort":"xhigh"}`) ||
		strings.Contains(fullGot, `"loading"`) {
		t.Fatalf("full after cold: %s", fullGot)
	}

	// Wait briefly for disk cache write after run.done closes.
	cacheFile := filepath.Join(dir, "herdr", "agent-models-cache.json")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(cacheFile); err == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := os.Stat(cacheFile); err != nil {
		t.Fatalf("disk cache not written: %v", err)
	}

	// 3. Fresh Service (simulated restart): loads from disk cache immediately with zero CLI calls.
	gate = make(chan struct{})
	s2 := makeSvc()
	restartGot := get(s2, "?agent=agy&fast=1")
	if calls.Load() != 1 {
		t.Fatalf("fresh restart hit disk cache; expected calls=1, got %d", calls.Load())
	}
	if !strings.Contains(restartGot, `"id":"gemini-4-neon-xhigh"`) ||
		!strings.Contains(restartGot, `"current":{"model":"gemini-4-neon-xhigh","effort":"xhigh"}`) ||
		strings.Contains(restartGot, `"loading"`) {
		t.Fatalf("restart from disk cache: %s", restartGot)
	}

	// 4. Stale (>5m): returns cached list immediately without waiting on gate, and failed refresh preserves good cache.
	advance(6 * time.Minute)
	replyMu.Lock()
	reply = ""
	replyMu.Unlock()
	staleGot := get(s2, "?agent=agy&fast=1")
	if !strings.Contains(staleGot, `"id":"gemini-4-neon-xhigh"`) || strings.Contains(staleGot, `"loading"`) {
		t.Fatalf("stale-while-revalidate: %s", staleGot)
	}
	close(gate)
	deadline = time.Now().Add(2 * time.Second)
	for calls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected background SWR call, got %d", calls.Load())
	}
	// Even after failed refresh, good cache is preserved!
	afterFail := get(s2, "?agent=agy")
	if !strings.Contains(afterFail, `"id":"gemini-4-neon-xhigh"`) {
		t.Fatalf("failed refresh should keep previous good models: %s", afterFail)
	}
}

func TestCodexModelCatalogJSONFromConfigToml(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	codexHome := filepath.Join(home, ".codex")
	project := filepath.Join(dir, "proj")
	if err := os.MkdirAll(codexHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(project, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	magpieCat := filepath.Join(home, "magpie", "codex-models.json")
	if err := os.MkdirAll(filepath.Dir(magpieCat), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(magpieCat, []byte(`{"models":[{"slug":"magpie/gpt-6.3","display_name":"GPT-6.3 via Magpie","visibility":"list","priority":1,"supported_reasoning_levels":[{"effort":"medium"},{"effort":"high"}]},{"slug":"magpie/gpt-6.2","visibility":"list","priority":2}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte("model_provider = \"magpie\"\nmodel_catalog_json = \"~/magpie/codex-models.json\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	none := ""
	s := &Service{DataDir: dir}
	s.models.roots = func(cwd string) AgentConfigRoots {
		return AgentConfigRoots{Env: map[string]string{}, Home: home, Cwd: cwd, Managed: &none}
	}
	get := func(q string) string {
		w := httptest.NewRecorder()
		if err := s.agentModelsRoute(w, httptest.NewRequest("GET", "/api/herdr/models"+q, nil), nil, false); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(w.Body.String())
	}

	got := get("?agent=codex")
	if !strings.Contains(got, `"id":"magpie/gpt-6.3"`) || !strings.Contains(got, `"id":"magpie/gpt-6.2"`) || !strings.Contains(got, `"current":{"model":"magpie/gpt-6.3"}`) {
		t.Fatalf("user config model_catalog_json failed: %s", got)
	}

	// Project .codex/config.toml relative model_catalog_json overrides user config.
	projCat := filepath.Join(project, ".codex", "proj-models.json")
	if err := os.WriteFile(projCat, []byte(`{"models":[{"slug":"proj/custom","visibility":"list","priority":0}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".codex", "config.toml"), []byte("model_catalog_json = \"proj-models.json\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gotProj := get("?agent=codex&cwd=" + url.QueryEscape(project))
	if !strings.Contains(gotProj, `"id":"proj/custom"`) || !strings.Contains(gotProj, `"current":{"model":"proj/custom"}`) {
		t.Fatalf("project config model_catalog_json failed: %s", gotProj)
	}

	// Missing custom catalog falls back to models_cache.json.
	if err := os.WriteFile(filepath.Join(codexHome, "models_cache.json"), []byte(`{"models":[{"slug":"cached-default","visibility":"list","priority":1}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte("model_catalog_json = \"/missing/file.json\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gotFb := get("?agent=codex")
	if !strings.Contains(gotFb, `"id":"cached-default"`) || !strings.Contains(gotFb, `"current":{"model":"cached-default"}`) {
		t.Fatalf("fallback to models_cache.json failed: %s", gotFb)
	}
}

func TestEnrichPiModelEffortsFromModelsJSON(t *testing.T) {
	dir := t.TempDir()
	agentDir := filepath.Join(dir, ".pi", "agent")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	storeJSON := `{
		"anthropic": {"models": [
			{"id": "claude-fable-5", "reasoning": true, "thinkingLevelMap": {"xhigh": "xhigh", "max": "max", "off": null}}
		]},
		"openai": {"models": [
			{"id": "chat-latest", "reasoning": true},
			{"id": "gpt-4.1", "reasoning": false}
		]}
	}`
	customJSON := `{"providers": {"magpie": {"models": [
		{"id": "workbuddy-ai/deepseek-v4.1-flash", "reasoning": true, "thinkingLevelMap": {"off": "none", "minimal": null, "low": "low", "medium": null, "high": "high", "xhigh": null, "max": "max"}}
	]}}}`
	if err := os.WriteFile(filepath.Join(agentDir, "models-store.json"), []byte(storeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "models.json"), []byte(customJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	listed := PiListedModels(strings.Join([]string{
		"provider  model                             context  max-out  thinking  images",
		"magpie    workbuddy-ai/deepseek-v4.1-flash  1M       128K     yes       yes",
		"anthropic claude-fable-5                    1M       128K     yes       yes",
		"openai    chat-latest                       200K     64K      yes       yes",
		"openai    gpt-4.1                           200K     64K      no        yes",
	}, "\n"))
	got := EnrichPiModelEfforts(listed, AgentConfigRoots{Home: dir, Env: map[string]string{}})
	byID := map[string]AgentModel{}
	for _, m := range got {
		byID[m.ID] = m
	}
	wantDeepseek := []string{"off", "low", "high", "max"}
	if ds := byID["magpie/workbuddy-ai/deepseek-v4.1-flash"]; !ds.HasEfforts || strings.Join(ds.Efforts, ",") != strings.Join(wantDeepseek, ",") {
		t.Fatalf("deepseek efforts = %v (has=%v), want %v", ds.Efforts, ds.HasEfforts, wantDeepseek)
	}
	wantFable := []string{"minimal", "low", "medium", "high", "xhigh", "max"}
	if fb := byID["anthropic/claude-fable-5"]; !fb.HasEfforts || strings.Join(fb.Efforts, ",") != strings.Join(wantFable, ",") {
		t.Fatalf("claude-fable-5 efforts = %v, want %v", fb.Efforts, wantFable)
	}
	wantChat := []string{"off", "minimal", "low", "medium", "high"}
	if ch := byID["openai/chat-latest"]; !ch.HasEfforts || strings.Join(ch.Efforts, ",") != strings.Join(wantChat, ",") {
		t.Fatalf("openai/chat-latest efforts = %v, want %v", ch.Efforts, wantChat)
	}
	if g4 := byID["openai/gpt-4.1"]; !g4.HasEfforts || len(g4.Efforts) != 0 {
		t.Fatalf("openai/gpt-4.1 efforts = %v (has=%v), want empty", g4.Efforts, g4.HasEfforts)
	}
}

func TestAgentModelsCodexAccount(t *testing.T) {
	home := t.TempDir()
	s := &Service{Runtime: &Runtime{Accounts: NewAgentAccounts("", home, nil)}}
	env := map[string]string{"CODEX_HOME": home}
	s.models.roots = func(cwd string) AgentConfigRoots { return AgentConfigRoots{Home: home, Cwd: cwd, Env: env} }
	for _, level := range []string{"low", "ultra"} {
		dir := t.TempDir()
		s.Runtime.Accounts.list = append(s.Runtime.Accounts.list, AgentAccount{ID: level, Agent: "codex", Dir: dir})
		catalog := `{"models":[{"slug":"demo","visibility":"list","supported_reasoning_levels":[{"effort":"` + level + `"}]}]}`
		if err := os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(catalog), 0600); err != nil {
			t.Fatal(err)
		}
	}
	get := func(id string) string {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/herdr/models?agent=codex&fast=1&account="+url.QueryEscape(id), nil)
		if err := s.agentModelsRoute(w, req, nil, false); err != nil {
			t.Fatal(err)
		}
		return w.Body.String()
	}
	for _, id := range []string{"low", "ultra", "low"} {
		if got := get(id); !strings.Contains(got, `"efforts":["`+id+`"]`) || !strings.Contains(got, `"current":{"model":"demo"`) {
			t.Fatalf("%s: %s", id, got)
		}
	}
	for _, id := range []string{"", s.Runtime.Accounts.list[0].Dir, "unknown"} {
		if got := get(id); !strings.Contains(got, `"models":[]`) {
			t.Fatalf("unexpected catalog for %q: %s", id, got)
		}
	}
}
