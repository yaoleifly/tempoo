package acp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
)

// agyInit is an initialize answer offering resume and the system prompt append.
func agyInit(appendOK bool) *jsjson.Object {
	caps := jsjson.Obj("loadSession", true, "sessionCapabilities", jsjson.Obj("resume", jsjson.NewObject()))
	if appendOK {
		caps.Set("_meta", jsjson.Obj("antigravity", jsjson.Obj("systemPrompt", jsjson.Obj("append", true))))
	}
	return jsjson.Obj("protocolVersion", 1, "agentCapabilities", caps, "authMethods", []any{})
}

func agyModel(t *testing.T, a *fakeAgent, s Settings) *Model {
	t.Helper()
	s.Command, s.Spawn, s.PersistSession = "agy", a.spawn(t), true
	if s.Session == nil {
		s.Session = jsjson.Obj("cwd", "/work", "mcpServers", []any{jsjson.Obj("name", "alma")})
	}
	return NewModel("", "", s)
}

func sysTurn(system string, history ...provider.Message) provider.Prompt {
	p := provider.Prompt{{Role: provider.RoleSystem, System: system}}
	return append(p, history...)
}

func userMsg(s string) provider.Message {
	return provider.Message{Role: provider.RoleUser, Content: []provider.Part{{Type: provider.PartText, Text: s}}}
}

func streamTurn(t *testing.T, m *Model, prompt provider.Prompt) {
	t.Helper()
	res, err := m.DoStream(context.Background(), provider.CallOptions{Prompt: prompt})
	if err != nil {
		t.Fatal(err)
	}
	collect(t, res)
}

func lastPrompt(a *fakeAgent) string {
	p, _ := mustGet(a.params(MethodSessionPrompt), "prompt").([]any)
	return jsjson.MarshalString(p)
}

func countMethod(a *fakeAgent, method string) int {
	n := 0
	for _, m := range a.methods() {
		if m == method {
			n++
		}
	}
	return n
}

func TestSplitLeadingSystem(t *testing.T) {
	prompt := provider.Prompt{
		{Role: provider.RoleSystem, System: "You are Alma."},
		{Role: provider.RoleSystem, System: "Skills: none."},
		userMsg("hi"),
		{Role: provider.RoleSystem, System: "legacy"},
	}
	system, rest := SplitLeadingSystem(prompt)
	if system != "You are Alma.\n\nSkills: none." || len(rest) != 2 || rest[1].System != "legacy" {
		t.Fatalf("system %q rest %d", system, len(rest))
	}
	if system, rest := SplitLeadingSystem(provider.Prompt{userMsg("x")}); system != "" || len(rest) != 1 {
		t.Fatalf("no system: %q %d", system, len(rest))
	}
}

func TestWithSystemPromptAppendKeepsMeta(t *testing.T) {
	base := jsjson.Obj("x", 1, "antigravity", jsjson.Obj("eagerMcpServers", []any{"a"}))
	got := jsjson.MarshalString(WithSystemPromptAppend(base, "P"))
	if got != `{"x":1,"antigravity":{"eagerMcpServers":["a"],"systemPrompt":{"append":"P"}}}` {
		t.Fatalf("meta %s", got)
	}
	if jsjson.MarshalString(base) != `{"x":1,"antigravity":{"eagerMcpServers":["a"]}}` {
		t.Fatalf("base changed: %s", jsjson.MarshalString(base))
	}
	if got := jsjson.MarshalString(WithSystemPromptAppend(nil, "P")); got != `{"antigravity":{"systemPrompt":{"append":"P"}}}` {
		t.Fatalf("meta %s", got)
	}
	if !AgentTakesSystemPromptAppend(agyInit(true)) || AgentTakesSystemPromptAppend(agyInit(false)) {
		t.Fatal("capability")
	}
}

func TestSystemPromptAppendOnSessionNew(t *testing.T) {
	a := newFakeAgent()
	a.initResult = agyInit(true)
	m := agyModel(t, a, Settings{SystemPromptAppend: true})
	defer m.ForceCleanup()
	streamTurn(t, m, sysTurn("You are Alma.", userMsg("earlier"),
		provider.Message{Role: provider.RoleAssistant, Content: []provider.Part{{Type: provider.PartText, Text: "reply"}}}, userMsg("hi")))
	if got := jsjson.MarshalString(a.params(MethodSessionNew)); got != `{"cwd":"/work","mcpServers":[{"name":"alma"}],"_meta":{"antigravity":{"systemPrompt":{"append":"You are Alma."}}}}` {
		t.Fatalf("session/new %s", got)
	}
	if got := lastPrompt(a); got != `[{"type":"text","text":"earlier"},{"type":"text","text":"Assistant: reply"},{"type":"text","text":"hi"}]` {
		t.Fatalf("prompt %s", got)
	}
	streamTurn(t, m, sysTurn("You are Alma.", userMsg("again")))
	if got := lastPrompt(a); got != `[{"type":"text","text":"again"}]` {
		t.Fatalf("prompt %s", got)
	}
	if n := countMethod(a, MethodSessionResume); n != 0 {
		t.Fatalf("%d resumes", n)
	}
}

func TestSystemPromptAppendResumesOpenSession(t *testing.T) {
	a := newFakeAgent()
	a.initResult = agyInit(true)
	m := agyModel(t, a, Settings{SystemPromptAppend: true})
	defer m.ForceCleanup()
	if _, err := m.InitSession(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if p := a.params(MethodSessionNew); p.Has("_meta") {
		t.Fatalf("session/new %s", jsjson.MarshalString(p))
	}
	streamTurn(t, m, sysTurn("You are Alma.", userMsg("hi")))
	if got := jsjson.MarshalString(a.params(MethodSessionResume)); got != `{"sessionId":"sess-1","cwd":"/work","mcpServers":[{"name":"alma"}],"_meta":{"antigravity":{"systemPrompt":{"append":"You are Alma."}}}}` {
		t.Fatalf("session/resume %s", got)
	}
	if got := lastPrompt(a); got != `[{"type":"text","text":"hi"}]` {
		t.Fatalf("prompt %s", got)
	}
}

func TestSystemPromptAppendResendInterval(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	sysNow = func() time.Time { return now }
	defer func() { sysNow = time.Now }()
	a := newFakeAgent()
	a.initResult = agentInit("@agentclientprotocol/codex-acp", true)
	m := agyModel(t, a, Settings{SystemPromptAppend: true})
	defer m.ForceCleanup()
	streamTurn(t, m, sysTurn("Date: Monday.", userMsg("one")))
	now = now.Add(time.Minute)
	streamTurn(t, m, sysTurn("Date: Tuesday.", userMsg("two")))
	if n := countMethod(a, MethodSessionResume); n != 0 {
		t.Fatalf("%d resumes inside the interval", n)
	}
	now = now.Add(SystemPromptResendInterval)
	streamTurn(t, m, sysTurn("Date: Tuesday.", userMsg("three")))
	if n := countMethod(a, MethodSessionResume); n != 1 {
		t.Fatalf("%d resumes", n)
	}
	if got := jsjson.MarshalString(mustGet(a.params(MethodSessionResume), "systemPrompt")); got != `{"mode":"append","content":[{"type":"text","text":"Date: Tuesday."}]}` {
		t.Fatalf("resume systemPrompt %s", got)
	}
	if got := lastPrompt(a); got != `[{"type":"text","text":"three"}]` {
		t.Fatalf("prompt %s", got)
	}
}

// agy reads the whole conversation again after a session/resume with another
// text: an open session keeps the prompt it has (GitHub #670, postmortem 727).
func TestSystemPromptAgyKeepsWhatItHas(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	sysNow = func() time.Time { return now }
	defer func() { sysNow = time.Now }()
	a := newFakeAgent()
	a.initResult = agyInit(true)
	m := agyModel(t, a, Settings{SystemPromptAppend: true})
	defer m.ForceCleanup()
	for _, day := range []string{"Monday", "Tuesday", "Wednesday"} {
		streamTurn(t, m, sysTurn("Date: "+day+".", userMsg("go")))
		now = now.Add(2 * SystemPromptResendInterval)
	}
	if n := countMethod(a, MethodSessionResume); n != 0 {
		t.Fatalf("%d resumes of an open agy session", n)
	}
	if got := m.SessionSystemPrompt(); got != "Date: Wednesday." {
		t.Fatalf("reopens with %q", got)
	}
}

// A turn on a parked session: one session/resume, with the turn's own text
// (GitHub #670: a first one without, a second one 50 ms later).
func TestSystemPromptParkedSessionIsResumedOnce(t *testing.T) {
	for name, init := range map[string]*jsjson.Object{
		"agy":   agyInit(true),
		"codex": agentInit("@agentclientprotocol/codex-acp", true),
	} {
		t.Run(name, func(t *testing.T) {
			a := newFakeAgent()
			a.initResult = init
			m := agyModel(t, a, Settings{SystemPromptAppend: true, ResumeSessionID: "old", ResumeSystem: "You were Alma."})
			defer m.ForceCleanup()
			m.ExpectSystemPrompt("You are Alma.\n")
			if _, err := m.InitSession(context.Background(), nil); err != nil {
				t.Fatal(err)
			}
			streamTurn(t, m, sysTurn("You are  Alma.", userMsg("hi")))
			if got := strings.Join(a.methods(), ","); got != "initialize,session/resume,session/prompt" {
				t.Fatalf("methods %s", got)
			}
			if got := jsjson.MarshalString(a.params(MethodSessionResume)); !strings.Contains(got, `"You are Alma."`) || strings.Contains(got, "were") {
				t.Fatalf("session/resume %s", got)
			}
		})
	}
}

// Its slash commands opened a parked session first: with the text it had, so
// a turn with the same text sends nothing, and a changed one goes at once.
func TestSystemPromptParkedSessionOpenedForItsCommands(t *testing.T) {
	for say, resumes := range map[string]int{"You are Alma.": 1, "You are Alma 2.": 2} {
		a := newFakeAgent()
		a.initResult = agyInit(true)
		m := agyModel(t, a, Settings{SystemPromptAppend: true, ResumeSessionID: "old", ResumeSystem: "You are Alma."})
		if _, err := m.InitSession(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
		if got := jsjson.MarshalString(mustGet(a.params(MethodSessionResume), "_meta")); got != `{"antigravity":{"systemPrompt":{"append":"You are Alma."}}}` {
			t.Fatalf("resume _meta %s", got)
		}
		for range 3 {
			streamTurn(t, m, sysTurn(say, userMsg("hi")))
		}
		if n := countMethod(a, MethodSessionResume); n != resumes {
			t.Fatalf("%q: %d resumes", say, n)
		}
		m.ForceCleanup()
	}
}

// A turn's new session has its text from the start.
func TestSystemPromptExpectedOnSessionNew(t *testing.T) {
	a := newFakeAgent()
	a.initResult = agyInit(true)
	m := agyModel(t, a, Settings{SystemPromptAppend: true})
	defer m.ForceCleanup()
	m.ExpectSystemPrompt("You are Alma.")
	if _, err := m.InitSession(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	streamTurn(t, m, sysTurn("You are Alma.", userMsg("hi")))
	if got := strings.Join(a.methods(), ","); got != "initialize,session/new,session/prompt" {
		t.Fatalf("methods %s", got)
	}
}

func TestSameText(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"a b", "a\n\nb ", true}, {"a b", "a c", false}, {"a b", "a b c", false}, {"a b c", "a b", false}, {"", " ", true}} {
		if sameText(c.a, c.b) != c.want {
			t.Errorf("sameText(%q, %q) = %v", c.a, c.b, !c.want)
		}
	}
}

func TestSystemPromptAppendOnReapedResume(t *testing.T) {
	a := newFakeAgent()
	a.initResult = agyInit(true)
	m := agyModel(t, a, Settings{SystemPromptAppend: true, ResumeSessionID: "old"})
	defer m.ForceCleanup()
	streamTurn(t, m, sysTurn("You are Alma.", userMsg("hi")))
	if got := strings.Join(a.methods(), ","); got != "initialize,session/resume,session/prompt" {
		t.Fatalf("methods %s", got)
	}
	if got := jsjson.MarshalString(mustGet(a.params(MethodSessionResume), "_meta")); got != `{"antigravity":{"systemPrompt":{"append":"You are Alma."}}}` {
		t.Fatalf("resume _meta %s", got)
	}
	if got := lastPrompt(a); got != `[{"type":"text","text":"hi"}]` {
		t.Fatalf("prompt %s", got)
	}
}

func TestSystemPromptInlineWithoutCapability(t *testing.T) {
	for _, tc := range []struct {
		name     string
		appendOK bool
		setting  bool
	}{{"agent lacks it", false, true}, {"not agy", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			a := newFakeAgent()
			a.initResult = agyInit(tc.appendOK)
			m := agyModel(t, a, Settings{SystemPromptAppend: tc.setting})
			defer m.ForceCleanup()
			streamTurn(t, m, sysTurn("You are Alma.", userMsg("hi")))
			if p := a.params(MethodSessionNew); p.Has("_meta") {
				t.Fatalf("session/new %s", jsjson.MarshalString(p))
			}
			if got := lastPrompt(a); got != `[{"type":"text","text":"System: You are Alma. "},{"type":"text","text":"hi"}]` {
				t.Fatalf("prompt %s", got)
			}
		})
	}
}

func TestSystemPromptInlineWhenResumeFails(t *testing.T) {
	a := newFakeAgent()
	a.initResult = agyInit(true)
	a.onLoad = func(a *fakeAgent, method string, p *jsjson.Object) (any, error) {
		return nil, errors.New("no")
	}
	m := agyModel(t, a, Settings{SystemPromptAppend: true})
	defer m.ForceCleanup()
	if _, err := m.InitSession(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	streamTurn(t, m, sysTurn("You are Alma.", userMsg("hi")))
	if n := countMethod(a, MethodSessionResume); n != 1 {
		t.Fatalf("%d resumes", n)
	}
	if got := lastPrompt(a); got != `[{"type":"text","text":"System: You are Alma. "},{"type":"text","text":"hi"}]` {
		t.Fatalf("prompt %s", got)
	}
}

// agentInit is an initialize answer offering resume, named name, with ACP's
// systemPrompt when std.
func agentInit(name string, std bool) *jsjson.Object {
	sc := jsjson.Obj("resume", jsjson.NewObject())
	if std {
		sc.Set("systemPrompt", jsjson.NewObject())
	}
	return jsjson.Obj("protocolVersion", 1, "agentCapabilities", jsjson.Obj("loadSession", true, "sessionCapabilities", sc),
		"agentInfo", jsjson.Obj("name", name, "version", "1.0.0"), "authMethods", []any{})
}

func TestAgentSystemPromptChannel(t *testing.T) {
	for _, tc := range []struct {
		init *jsjson.Object
		want SystemPromptChannel
	}{
		{agentInit("@agentclientprotocol/codex-acp", true), SystemPromptACP},
		{agentInit("@agentclientprotocol/claude-agent-acp", true), SystemPromptACP},
		{agyInit(true), SystemPromptAgy},
		{agentInit("acp-extension-claude", false), SystemPromptClaude},
		{agentInit("gemini-cli", false), ""},
		{agyInit(false), ""},
		{jsjson.NewObject(), ""},
	} {
		if got := AgentSystemPromptChannel(tc.init); got != tc.want {
			t.Errorf("%s: %q, want %q", jsjson.MarshalString(tc.init), got, tc.want)
		}
	}
}

// codex-acp titles a session from its first message: with the system prompt
// as ACP's systemPrompt, that is the user's, not "System: You are running
// inside Alma…" (every Alma session read "Alma persona and behavior rules"
// in the Codex app, X: @yuhaijun).
func TestSystemPromptACPOnSessionNew(t *testing.T) {
	a := newFakeAgent()
	a.initResult = agentInit("@agentclientprotocol/codex-acp", true)
	m := agyModel(t, a, Settings{SystemPromptAppend: true})
	defer m.ForceCleanup()
	streamTurn(t, m, sysTurn("You are running inside Alma.", userMsg("fix the build")))
	if got := jsjson.MarshalString(a.params(MethodSessionNew)); got != `{"cwd":"/work","mcpServers":[{"name":"alma"}],"systemPrompt":{"mode":"append","content":[{"type":"text","text":"You are running inside Alma."}]}}` {
		t.Fatalf("session/new %s", got)
	}
	if got := lastPrompt(a); got != `[{"type":"text","text":"fix the build"}]` {
		t.Fatalf("prompt %s", got)
	}
	streamTurn(t, m, sysTurn("You are running inside Alma.", userMsg("again")))
	if n := countMethod(a, MethodSessionResume); n != 0 {
		t.Fatalf("%d resumes", n)
	}
}

func TestSystemPromptACPResumes(t *testing.T) {
	t.Run("other ACP agent's open session", func(t *testing.T) {
		a := newFakeAgent()
		a.initResult = agentInit("@agentclientprotocol/claude-agent-acp", true)
		m := agyModel(t, a, Settings{SystemPromptAppend: true})
		defer m.ForceCleanup()
		if _, err := m.InitSession(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
		streamTurn(t, m, sysTurn("You are Alma.", userMsg("hi")))
		if got := jsjson.MarshalString(a.params(MethodSessionResume)); got != `{"sessionId":"sess-1","cwd":"/work","mcpServers":[{"name":"alma"}],"systemPrompt":{"mode":"append","content":[{"type":"text","text":"You are Alma."}]}}` {
			t.Fatalf("session/resume %s", got)
		}
		if got := lastPrompt(a); got != `[{"type":"text","text":"hi"}]` {
			t.Fatalf("prompt %s", got)
		}
	})
	t.Run("reaped session", func(t *testing.T) {
		a := newFakeAgent()
		a.initResult = agentInit("@agentclientprotocol/codex-acp", true)
		m := agyModel(t, a, Settings{SystemPromptAppend: true, ResumeSessionID: "old"})
		defer m.ForceCleanup()
		streamTurn(t, m, sysTurn("You are Alma.", userMsg("hi")))
		if got := strings.Join(a.methods(), ","); got != "initialize,session/resume,session/prompt" {
			t.Fatalf("methods %s", got)
		}
		if got := jsjson.MarshalString(mustGet(a.params(MethodSessionResume), "systemPrompt")); got != `{"mode":"append","content":[{"type":"text","text":"You are Alma."}]}` {
			t.Fatalf("resume systemPrompt %s", got)
		}
	})
}

func TestCodexPrewarmedSessionGetsPromptAndKeepsOptions(t *testing.T) {
	a := newFakeAgent()
	init := agentInit("@agentclientprotocol/codex-acp", true)
	caps, _ := mustGet(init, "agentCapabilities").(*jsjson.Object)
	sc, _ := mustGet(caps, "sessionCapabilities").(*jsjson.Object)
	sc.Set("close", jsjson.NewObject())
	a.initResult = init
	created := 0
	a.newSession = func(_ *jsjson.Object) any {
		created++
		return jsjson.Obj("sessionId", fmt.Sprintf("sess-%d", created),
			"models", jsjson.Obj("currentModelId", "default", "availableModels", []any{jsjson.Obj("modelId", "default"), jsjson.Obj("modelId", "picked")}),
			"modes", jsjson.Obj("currentModeId", "workspace-write", "availableModes", []any{jsjson.Obj("id", "workspace-write"), jsjson.Obj("id", "read-only")}))
	}
	// The real adapter refuses this request before its first persisted turn.
	a.onLoad = func(_ *fakeAgent, _ string, _ *jsjson.Object) (any, error) {
		return nil, InvalidParams(nil, "Changing systemPrompt requires a persisted session. Create a new session instead")
	}
	m := agyModel(t, a, Settings{SystemPromptAppend: true, Session: jsjson.Obj(
		"cwd", "/work", "mcpServers", []any{jsjson.Obj("name", "alma")},
		"additionalDirectories", []any{"/extra"}, "_meta", jsjson.Obj("keep", true),
		"configOptions", []any{jsjson.Obj("configId", "reasoning_effort", "value", "low")})})
	defer m.ForceCleanup()
	ctx := context.Background()
	if _, err := m.InitSession(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := m.SetModel(ctx, "picked"); err != nil {
		t.Fatal(err)
	}
	if err := m.SetMode(ctx, "read-only"); err != nil {
		t.Fatal(err)
	}
	for _, option := range []*jsjson.Object{
		jsjson.Obj("configId", "reasoning_effort", "value", "high"),
		jsjson.Obj("configId", "fast-mode", "value", "fast"),
		jsjson.Obj("configId", "collaboration_mode", "value", "plan"),
		jsjson.Obj("configId", "custom-boolean", "value", false),
	} {
		option.Set("sessionId", "sess-1")
		if _, err := m.Connection().SetSessionConfigOption(ctx, option); err != nil {
			t.Fatal(err)
		}
	}
	started := ""
	m.SetAfterStartSession(func(context.Context) { started = m.SessionID() })
	system := strings.Repeat("Alma instruction. ", 700)
	for _, question := range []string{"What is the user's real question?", "second", "third"} {
		streamTurn(t, m, sysTurn(system, userMsg(question)))
		if got := lastPrompt(a); got != jsjson.MarshalString([]any{text(question)}) {
			t.Fatalf("prompt was changed: %s", got)
		}
	}
	if m.SessionID() != "sess-2" || started != "sess-2" || m.CurrentModelID() != "picked" || m.CurrentModeID() != "read-only" {
		t.Fatalf("lost choices: session=%s hook=%s model=%s mode=%s", m.SessionID(), started, m.CurrentModelID(), m.CurrentModeID())
	}
	if countMethod(a, MethodSessionNew) != 2 || countMethod(a, MethodSessionResume) != 0 || countMethod(a, MethodSessionClose) != 1 {
		t.Fatalf("unexpected lifecycle: %v", a.methods())
	}
	p := a.params(MethodSessionNew)
	if p.GetString("cwd") != "/work" || jsjson.MarshalString(mustGet(p, "additionalDirectories")) != `["/extra"]` || jsjson.MarshalString(mustGet(p, "_meta")) != `{"keep":true}` {
		t.Fatalf("lost session params: %s", jsjson.MarshalString(p))
	}
	if got := jsjson.MarshalString(mustGet(p, "configOptions")); got != `[{"configId":"reasoning_effort","value":"high"},{"configId":"fast-mode","value":"fast"},{"configId":"collaboration_mode","value":"plan"},{"configId":"custom-boolean","value":false,"type":"boolean"}]` {
		t.Fatalf("lost config options: %s", got)
	}
	sp, _ := mustGet(p, "systemPrompt").(*jsjson.Object)
	content, _ := mustGet(sp, "content").([]any)
	block, _ := content[0].(*jsjson.Object)
	if a.params(MethodSessionClose).GetString("sessionId") != "sess-1" || block.GetString("text") != strings.TrimSpace(system) {
		t.Fatal("wrong session closed or missing system prompt")
	}
}

func TestCodexPrewarmedReplacementFailureDoesNotSendInline(t *testing.T) {
	a := newFakeAgent()
	a.initResult = agentInit("@agentclientprotocol/codex-acp", true)
	created := 0
	a.newSession = func(_ *jsjson.Object) any {
		created++
		if created == 1 {
			return jsjson.Obj("sessionId", "warm")
		}
		return jsjson.NewObject()
	}
	m := agyModel(t, a, Settings{SystemPromptAppend: true})
	defer m.ForceCleanup()
	if _, err := m.InitSession(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	_, err := m.DoStream(context.Background(), provider.CallOptions{Prompt: sysTurn("System instructions", userMsg("question"))})
	if err == nil || countMethod(a, MethodSessionPrompt) != 0 || m.SessionID() != "warm" {
		t.Fatalf("failed replacement sent a prompt or lost the session: err=%v methods=%v session=%s", err, a.methods(), m.SessionID())
	}
}

func TestCodexWarmModelConfigIDDoesNotUseDecoratedLegacyIDs(t *testing.T) {
	a := newFakeAgent()
	a.initResult = agentInit("@agentclientprotocol/codex-acp", true)
	created := 0
	a.newSession = func(_ *jsjson.Object) any {
		created++
		model := "default"
		if created > 1 {
			model = "picked"
		}
		return jsjson.Obj("sessionId", fmt.Sprintf("sess-%d", created),
			"models", jsjson.Obj("currentModelId", model+"[high]", "availableModels", []any{jsjson.Obj("modelId", "default[high]"), jsjson.Obj("modelId", "picked[high]")}),
			"configOptions", []any{jsjson.Obj("id", "model", "category", "model", "currentValue", model)})
	}
	m := agyModel(t, a, Settings{SystemPromptAppend: true})
	defer m.ForceCleanup()
	ctx := context.Background()
	if _, err := m.InitSession(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Connection().SetSessionConfigOption(ctx, jsjson.Obj("sessionId", "sess-1", "configId", "model", "value", "picked")); err != nil {
		t.Fatal(err)
	}
	m.SetCurrentModelID("picked") // syncAcpSessionModel's config-option path
	streamTurn(t, m, sysTurn("Alma instructions", userMsg("question")))
	if m.CurrentModelID() != "picked" || countMethod(a, MethodSessionSetModel) != 0 || lastPrompt(a) != `[{"type":"text","text":"question"}]` {
		t.Fatalf("base model id fell through to legacy set_model: %v", a.methods())
	}
}

func TestCodexUsedSessionIsResumedRatherThanReplaced(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	sysNow = func() time.Time { return now }
	defer func() { sysNow = time.Now }()
	a := newFakeAgent()
	a.initResult = agentInit("@agentclientprotocol/codex-acp", true)
	m := agyModel(t, a, Settings{SystemPromptAppend: true})
	defer m.ForceCleanup()
	streamTurn(t, m, sysTurn("Monday", userMsg("one")))
	now = now.Add(SystemPromptResendInterval)
	streamTurn(t, m, sysTurn("Tuesday", userMsg("two")))
	if countMethod(a, MethodSessionNew) != 1 || countMethod(a, MethodSessionResume) != 1 || m.SessionID() != "sess-1" {
		t.Fatalf("history session replaced: %v", a.methods())
	}
}

func TestCodexWarmModeRestoreFailureKeepsOriginalModeForRetry(t *testing.T) {
	a := newFakeAgent()
	init := agentInit("@agentclientprotocol/codex-acp", true)
	caps, _ := mustGet(init, "agentCapabilities").(*jsjson.Object)
	sc, _ := mustGet(caps, "sessionCapabilities").(*jsjson.Object)
	sc.Set("close", jsjson.NewObject())
	a.initResult = init
	created := 0
	a.newSession = func(_ *jsjson.Object) any {
		created++
		return jsjson.Obj("sessionId", fmt.Sprintf("sess-%d", created),
			"modes", jsjson.Obj("currentModeId", "workspace-write", "availableModes", []any{jsjson.Obj("id", "workspace-write"), jsjson.Obj("id", "read-only")}))
	}
	a.onSetMode = func(p *jsjson.Object) (any, error) {
		if p.GetString("sessionId") == "sess-2" {
			return nil, errors.New("mode unavailable")
		}
		return jsjson.NewObject(), nil
	}
	m := agyModel(t, a, Settings{SystemPromptAppend: true})
	defer m.ForceCleanup()
	ctx := context.Background()
	if _, err := m.InitSession(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := m.SetMode(ctx, "read-only"); err != nil {
		t.Fatal(err)
	}
	_, err := m.DoStream(ctx, provider.CallOptions{Prompt: sysTurn("Alma", userMsg("question"))})
	if err == nil || countMethod(a, MethodSessionPrompt) != 0 || m.SessionID() != "sess-1" || m.CurrentModeID() != "read-only" {
		t.Fatalf("failed restore lost the original mode: err=%v session=%s mode=%s", err, m.SessionID(), m.CurrentModeID())
	}
	if a.params(MethodSessionClose).GetString("sessionId") != "sess-2" {
		t.Fatal("failed replacement was not closed")
	}
	streamTurn(t, m, sysTurn("Alma", userMsg("question")))
	if m.SessionID() != "sess-3" || m.CurrentModeID() != "read-only" || a.params(MethodSessionClose).GetString("sessionId") != "sess-1" {
		t.Fatal("retry did not preserve the original mode")
	}
}

func TestSystemPromptClaudeMeta(t *testing.T) {
	t.Run("session/new", func(t *testing.T) {
		a := newFakeAgent()
		a.initResult = agentInit("acp-extension-claude", false)
		m := agyModel(t, a, Settings{SystemPromptAppend: true})
		defer m.ForceCleanup()
		streamTurn(t, m, sysTurn("You are Alma.", userMsg("hi")))
		if got := jsjson.MarshalString(a.params(MethodSessionNew)); got != `{"cwd":"/work","mcpServers":[{"name":"alma"}],"_meta":{"systemPrompt":{"append":"You are Alma."}}}` {
			t.Fatalf("session/new %s", got)
		}
		if got := lastPrompt(a); got != `[{"type":"text","text":"hi"}]` {
			t.Fatalf("prompt %s", got)
		}
	})
	// A resume of a session acp-extension-claude holds open changes nothing there.
	t.Run("open session keeps it inline", func(t *testing.T) {
		a := newFakeAgent()
		a.initResult = agentInit("acp-extension-claude", false)
		m := agyModel(t, a, Settings{SystemPromptAppend: true})
		defer m.ForceCleanup()
		if _, err := m.InitSession(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
		streamTurn(t, m, sysTurn("You are Alma.", userMsg("hi")))
		if n := countMethod(a, MethodSessionResume); n != 0 {
			t.Fatalf("%d resumes", n)
		}
		if got := lastPrompt(a); got != `[{"type":"text","text":"System: You are Alma. "},{"type":"text","text":"hi"}]` {
			t.Fatalf("prompt %s", got)
		}
	})
}

// Nobody picked a model: the decorated id the first session opened with is
// not put back (it would reset the thinking depth, and Codex refuses one that
// is not in its list, which failed every turn of the chat).
func TestCodexWarmSessionKeepsTheModelItOpenedWith(t *testing.T) {
	a := newFakeAgent()
	a.initResult = agentInit("@agentclientprotocol/codex-acp", true)
	created := 0
	a.newSession = func(_ *jsjson.Object) any {
		created++
		return jsjson.Obj("sessionId", fmt.Sprintf("sess-%d", created),
			"models", jsjson.Obj("currentModelId", "my-own[high]", "availableModels", []any{jsjson.Obj("modelId", "default[high]")}),
			"configOptions", []any{jsjson.Obj("id", "model", "category", "model", "currentValue", "my-own")})
	}
	m := agyModel(t, a, Settings{SystemPromptAppend: true})
	defer m.ForceCleanup()
	if _, err := m.InitSession(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	streamTurn(t, m, sysTurn("Alma instructions", userMsg("question")))
	if created != 2 || countMethod(a, MethodSessionSetModel) != 0 || lastPrompt(a) != `[{"type":"text","text":"question"}]` {
		t.Fatalf("created %d sessions, methods %v, prompt %s", created, a.methods(), lastPrompt(a))
	}
}
