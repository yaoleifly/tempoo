package herdr

import (
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// What `claude` 2.1.332 answers the handshake with; one row is a version
// the account is offered besides the aliases'.
const claudeAnswer = `{"type":"system","subtype":"ui_invalidate","kinds":["models"]}
{"type":"control_response","response":{"subtype":"success","request_id":"alma-models","response":{"commands":[],"models":[` +
	`{"value":"default","resolvedModel":"claude-opus-5-6","displayName":"Default (recommended)","description":"Use the default model (currently Opus 5.6) · $4/$20 per Mtok"},` +
	`{"value":"opus","resolvedModel":"claude-opus-5-6","displayName":"Opus","description":"Opus 5.6 · For complex work and everyday tasks","supportsEffort":true,"supportedEffortLevels":["low","medium","high","xhigh","max"]},` +
	`{"value":"fable","resolvedModel":"claude-fable-5-2","displayName":"Fable","description":"Fable 5.2 · For your toughest challenges"},` +
	`{"value":"sonnet","resolvedModel":"claude-sonnet-5-6","displayName":"Sonnet","description":"Sonnet 5.6 · Most efficient for simpler tasks"},` +
	`{"value":"haiku","resolvedModel":"claude-haiku-5-5","displayName":"Haiku","description":"Haiku 5.5 · Fastest for quick answers"},` +
	`{"value":"claude-sonnet-5-5","resolvedModel":"claude-sonnet-5-5","displayName":"Sonnet 5.5","description":"older"},` +
	`{"value":"claude-opus-4-1","displayName":"Opus 4.1","disabled":true}],"account":{}}}}
`

func rowsOf(l []AgentModel) []string {
	out := []string{}
	for _, m := range l {
		out = append(out, m.ID+"="+m.Label)
	}
	return out
}

func TestClaudeListedModels(t *testing.T) {
	answer := func(rows string) string {
		return `{"type":"control_response","response":{"subtype":"success","response":{"models":[` + rows + `]}}}` + "\n"
	}
	for _, c := range []struct {
		name, out string
		want      []string
	}{
		{"an account's list", claudeAnswer, []string{"opus=Opus 5.6", "fable=Fable 5.2", "sonnet=Sonnet 5.6", "haiku=Haiku 5.5", "claude-sonnet-5-5=Sonnet 5.5"}},
		// On Bedrock the alias sonnet runs 4.5: the row called "Sonnet" isn't it.
		{"Bedrock", answer(`{"value":"us.anthropic.claude-sonnet-5-5","resolvedModel":"us.anthropic.claude-sonnet-5-5","displayName":"Sonnet"},` +
			`{"value":"us.anthropic.claude-sonnet-4-6[1m]","resolvedModel":"us.anthropic.claude-sonnet-4-6[1m]","displayName":"Sonnet 4.6 (1M context)"},` +
			`{"value":"us.anthropic.claude-opus-4-6-v1","resolvedModel":"us.anthropic.claude-opus-4-6-v1","displayName":"Opus 4.6"},` +
			`{"value":"haiku","resolvedModel":"us.anthropic.claude-haiku-4-5-20251001-v1:0","displayName":"Haiku"}`),
			[]string{"us.anthropic.claude-sonnet-5-5=Sonnet 5.5", "us.anthropic.claude-sonnet-4-6[1m]=Sonnet 4.6 (1M context)", "us.anthropic.claude-opus-4-6-v1=Opus 4.6", "haiku=Haiku 4.5"}},
		{"an alias pointed elsewhere", answer(`{"value":"sonnet","resolvedModel":"glm-4.6","displayName":"glm-4.6"},{"value":"opus","resolvedModel":"claude-sonnet-5-5","displayName":"Sonnet 5.5"}`),
			[]string{"sonnet=Sonnet · glm-4.6", "opus=Opus · Sonnet 5.5"}},
		{"names as a later one may write them", answer(`{"value":"sonnet","resolvedModel":"claude-sonnet-5-6","displayName":"Sonnet 5.6"},{"value":"opus[1m]","resolvedModel":"claude-opus-5-6[1m]","displayName":"Opus (1M context)"},{"value":"claude-opus-5-5","displayName":""}`),
			[]string{"sonnet=Sonnet 5.6", "opus[1m]=Opus 5.6 (1M context)", "claude-opus-5-5=Opus 5.5"}},
		{"no version said", answer(`{"value":"opus","displayName":"Opus"},{"value":"my-model","displayName":"my-model"},{"value":"two words","displayName":"x"}`), []string{"opus=Opus", "my-model="}},
		{"an error", `{"type":"control_response","response":{"subtype":"error","error":"Unsupported control request subtype: initialize"}}`, []string{}},
		{"an old one", "error: unknown option '--strict-mcp-config'\n", []string{}},
		{"nothing", "", []string{}},
	} {
		if got := rowsOf(ClaudeListedModels(c.out)); !slices.Equal(got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

// Claude Code's list comes first, what it doesn't list stays, and the user's
// own settings are added as they were (X: @liukaybee).
func TestClaudeModelsWithListed(t *testing.T) {
	listed := ClaudeListedModels(claudeAnswer)
	aliases := []string{"opus=Opus 5.6", "fable=Fable 5.2", "sonnet=Sonnet 5.6", "haiku=Haiku 5.5", "claude-sonnet-5-5=Sonnet 5.5", "opusplan=Opus Plan Mode", "opus[1m]=Opus (1M context)", "sonnet[1m]=Sonnet (1M context)"}
	for _, c := range []struct {
		name, settings string
		want           []string
	}{
		{"nothing set", "", aliases},
		{"a model one of them is", `{"model":"claude-opus-5-6"}`, aliases},
		{"a version not listed", `{"model":"claude-opus-5-5"}`, append(slices.Clone(aliases), "claude-opus-5-5=")},
		{"a gateway's own", `{"model":"kiro/claude-opus-5-6"}`, append(slices.Clone(aliases), "kiro/claude-opus-5-6=")},
		{"an alias pointed elsewhere", `{"env":{"ANTHROPIC_DEFAULT_SONNET_MODEL":"glm-4.6"}}`,
			[]string{"opus=Opus 5.6", "fable=Fable 5.2", "sonnet=Sonnet · glm-4.6", "haiku=Haiku 5.5", "claude-sonnet-5-5=Sonnet 5.5", "opusplan=Opus Plan Mode", "opus[1m]=Opus (1M context)", "sonnet[1m]=Sonnet (1M context) · glm-4.6"}},
	} {
		home, none := t.TempDir(), ""
		os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
		if c.settings != "" {
			os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(c.settings), 0o644)
		}
		got := rowsOf(ClaudeModels(AgentConfigRoots{Env: map[string]string{}, Home: home, Managed: &none}, listed))
		if !slices.Equal(got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
	if claudeModels[0].Label != "Opus" || len(claudeModels) != 7 {
		t.Errorf("the aliases were written to: %+v", claudeModels)
	}
}

func TestClaudeModelsRouteListed(t *testing.T) {
	dir, none := t.TempDir(), ""
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	var runs atomic.Int32
	var out atomic.Value
	out.Store("")
	gate := make(chan struct{}, 8)
	open := func() *Service {
		s := &Service{DataDir: dir, now: func() time.Time { return now }}
		s.models.roots = func(cwd string) AgentConfigRoots {
			return AgentConfigRoots{Env: map[string]string{}, Home: filepath.Join(dir, "home"), Cwd: cwd, Managed: &none}
		}
		s.models.list = func(name string, args ...string) (string, error) {
			if name != "claude" || !slices.Equal(args, claudeListArgs) {
				t.Errorf("asked %s %q", name, args)
			}
			runs.Add(1)
			<-gate
			if a := out.Load().(string); a != "" {
				return a, nil
			}
			return "", errors.New("no claude")
		}
		return s
	}
	s := open()
	get := func(q string) string {
		w := httptest.NewRecorder()
		if err := s.agentModelsRoute(w, httptest.NewRequest("GET", "/api/herdr/models?agent=claude"+q, nil), nil, false); err != nil {
			t.Fatal(err)
		}
		return w.Body.String()
	}
	settle := func() {
		for range 400 {
			s.models.mu.Lock()
			n := len(s.models.inflight)
			s.models.mu.Unlock()
			if n == 0 {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("still running")
	}

	// Cold and fast: the aliases at once, and more to come.
	if got := get("&fast=1"); !strings.Contains(got, `{"id":"sonnet","label":"Sonnet"}`) || !strings.Contains(got, `"loading":true`) {
		t.Fatal(got)
	}
	// It can't say: the aliases, and it isn't asked again for a while.
	gate <- struct{}{}
	if got := get(""); !strings.Contains(got, `{"id":"sonnet","label":"Sonnet"}`) || strings.Contains(got, "loading") {
		t.Fatal(got)
	}
	settle()
	get("")
	get("&fast=1")
	if runs.Load() != 1 {
		t.Fatalf("%d runs", runs.Load())
	}
	// Then it can.
	now = now.Add(piModelsTTL + time.Second)
	out.Store(claudeAnswer)
	gate <- struct{}{}
	want := `{"models":[{"id":"opus","label":"Opus 5.6"},{"id":"fable","label":"Fable 5.2"},{"id":"sonnet","label":"Sonnet 5.6"},{"id":"haiku","label":"Haiku 5.5"},{"id":"claude-sonnet-5-5","label":"Sonnet 5.5"},` +
		`{"id":"opusplan","label":"Opus Plan Mode"},{"id":"opus[1m]","label":"Opus (1M context)"},{"id":"sonnet[1m]","label":"Sonnet (1M context)"}],`
	if got := get(""); !strings.HasPrefix(got, want) {
		t.Fatal(got)
	}
	settle()
	now = now.Add(claudeListTTL - time.Minute)
	get("")
	if runs.Load() != 2 {
		t.Fatalf("%d runs", runs.Load())
	}
	// Kept over a restart, and still shown while it is asked again, or when
	// it can't say this time.
	time.Sleep(50 * time.Millisecond)
	s = open()
	now = now.Add(2 * time.Minute)
	out.Store("")
	if got := get("&fast=1"); !strings.HasPrefix(got, want) || strings.Contains(got, "loading") {
		t.Fatal(got)
	}
	gate <- struct{}{}
	settle()
	if got := get(""); !strings.HasPrefix(got, want) || runs.Load() != 3 {
		t.Fatal(runs.Load(), got)
	}
	// Seen as installed, it is asked ahead of the first menu.
	now = now.Add(piModelsTTL + time.Second)
	gate <- struct{}{}
	s.WarmAgentModels([]string{"claude"})
	settle()
	if runs.Load() != 4 {
		t.Fatalf("%d runs", runs.Load())
	}
}

// The user's hooks and key scripts stay out of it, and the handshake is all
// that is sent.
func TestClaudeListCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for claude")
	}
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	os.MkdirAll(bin, 0o755)
	script := "#!/bin/sh\npwd -P > \"$HOME/cwd\"\nprintf '%s\\n' \"$@\" > \"$HOME/args\"\necho \"$DISABLE_AUTOUPDATER\" > \"$HOME/env\"\ncat > \"$HOME/stdin\"\ncat \"$HOME/answer\"\n"
	os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755)
	os.WriteFile(filepath.Join(home, "answer"), []byte(claudeAnswer), 0o644)
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := runListCommand("claude", claudeListArgs...)
	if err != nil || len(ClaudeListedModels(out)) != 5 {
		t.Fatalf("%v %q", err, out)
	}
	read := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(home, name))
		return strings.TrimSpace(string(b))
	}
	real, _ := filepath.EvalSymlinks(home)
	if read("cwd") != real || read("env") != "1" || read("stdin") != strings.TrimSpace(claudeListRequest) {
		t.Errorf("ran in %q with %q, given %q", read("cwd"), read("env"), read("stdin"))
	}
	args := read("args")
	for _, off := range []string{`"disableAllHooks":true`, `"apiKeyHelper":""`, `"awsAuthRefresh":""`, `"awsCredentialExport":""`, `"gcpAuthRefresh":""`, `"otelHeadersHelper":""`, "--no-session-persistence", "--strict-mcp-config"} {
		if !strings.Contains(args, off) {
			t.Errorf("no %s in %s", off, args)
		}
	}
}
