package turnprep

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// TestG7dCompose: Go's turn_run agrees key by key with Node's, a changed
// key is a mismatch, a key Go has no builder for is not composed, a gated
// key Node keeps is left out, and the clocks are never compared.
func TestG7dCompose(t *testing.T) {
	t.Setenv("ALMA_NODE_GEN_LIFECYCLE", "")
	t.Setenv("ALMA_NODE_GEN_MODEL_WIRE", "")
	buf := captureLog(t)
	ins := jsonx.NewObject()
	ins.Set("parentId", "u1")
	q := &Request{ThreadID: "t", RetryKnown: true, TurnID: "turn-1", UIMessageID: "ui1", TraceByGo: true,
		SavedUser: &SavedUserInputs{ID: "u1", TurnStartedAtMs: 1700},
		Workspace: &WorkspaceInputs{},
		Keys:      []string{"Bash"}, SkillIDs: []string{}, Memories: []any{},
		Stream: BuildStream(StreamInputs{ModelID: "m", OverflowDir: "/o"}),
		Insert: ins, Tail: &nodebridge.TurnSystemTail{QuickChat: true},
		Head: &Head{SystemPrompt: "sys", DynamicContext: "dyn"}}
	c := Compose(q)
	node := *c.P
	node.GoPrepare = &nodebridge.TurnGoPrepare{ID: "t:gp1"}
	node.GenerationRequestedAtMs = 123 // a clock: never compared
	node.IsGeminiTextModel = true      // no Go builder yet
	b, _ := json.Marshal(&node)
	outs := CheckCompose(q, "t", b)
	seen := map[string]Outcome{}
	for _, o := range outs {
		seen[o.Part] = o
		if o.Part == "isGeminiTextModel" {
			if o.Why != "no Go builder" {
				t.Fatalf("isGeminiTextModel: %+v", o)
			}
			continue
		}
		if !o.Agrees && o.Why == "" {
			t.Fatalf("%s: %+v", o.Part, o)
		}
	}
	for _, k := range []string{"threadId", "turnId", "savedUserMessageId", "uiMessageId", "messageStorageId", "traceByGo",
		"effectiveToolKeys", "streamTimeoutMs", "insertOptions", "systemPrompt", "systemTailInGo", "turnStartedAtMs", "kind"} {
		if !seen[k].Agrees {
			t.Fatalf("%s: %+v\n%s", k, seen[k], buf)
		}
	}
	if _, ok := seen["generationRequestedAtMs"]; ok {
		t.Fatal("a clock compared")
	}
	if _, ok := seen["goPrepare"]; ok {
		t.Fatal("the handshake compared")
	}
	if c.P.MessageStorageID != "t--ui1" || c.P.RetryReplacementStorageID != nil {
		t.Fatalf("stream ids: %q %v", c.P.MessageStorageID, c.P.RetryReplacementStorageID)
	}
	if !strings.Contains(buf.String(), "[GoCompose] thread t: not composed isGeminiTextModel (no Go builder)") ||
		strings.Contains(buf.String(), "[GoCompose] mismatch") {
		t.Fatal(buf.String())
	}

	// A changed key mismatches; a gated key Node leaves out is not compared.
	buf.Reset()
	node.SystemPrompt = "other"
	node.SystemTailInGo = nil
	b, _ = json.Marshal(&node)
	outs = CheckCompose(q, "t", b)
	mm := 0
	for _, o := range outs {
		if o.Part == "systemTailInGo" {
			t.Fatalf("gated key compared: %+v", o)
		}
		if !o.Agrees && o.Why == "" {
			mm++
			if o.Part != "systemPrompt" {
				t.Fatalf("%s: %+v", o.Part, o)
			}
		}
	}
	if mm != 1 || !strings.Contains(buf.String(), "[GoCompose] mismatch systemPrompt, thread t: at 1: go \"sys\\\"\"") {
		t.Fatalf("%d mismatches:\n%s", mm, buf)
	}

	// A retry's replacement row is the stream's; no history section leaves
	// the lifecycle keys Node's.
	q.RetryOf = "a1"
	if c := Compose(q); c.P.RetryReplacementStorageID == nil || *c.P.RetryReplacementStorageID != "t--ui1" {
		t.Fatalf("retry replacement: %v", c.P.RetryReplacementStorageID)
	}
	q.RetryKnown = false
	if c := Compose(q); c.Owned["turnId"] || c.Not["turnId"] != "no history section" {
		t.Fatalf("turnId without a history section: owned %v why %q", c.Owned["turnId"], c.Not["turnId"])
	}

	// A retry attempt of a send Go entered: the counts Go's shell sent; a
	// send Go did not enter leaves retry Node's.
	q.RetryKnown = true
	q.Entered = &nodebridge.TurnEnteredFacts{}
	q.Retry = &nodebridge.TurnRetryState{Empty: 1, Attempt: 2, Failures: 3, Progressed: true}
	if c := Compose(q); !c.Owned["retry"] || !reflect.DeepEqual(c.P.Retry, &nodebridge.TurnRetryState{Empty: 1, Attempt: 2, Failures: 3, Progressed: true}) {
		t.Fatalf("retry: owned %v %+v", c.Owned["retry"], c.P.Retry)
	}
	q.Retry = nil
	if c := Compose(q); !c.Owned["retry"] || c.P.Retry != nil {
		t.Fatalf("first attempt: owned %v %+v", c.Owned["retry"], c.P.Retry)
	}
	q.Entered = nil
	if c := Compose(q); c.Owned["retry"] || !strings.Contains(c.Not["retry"], "not a send Go entered") {
		t.Fatalf("not entered: %q", c.Not["retry"])
	}

	// The kill switch.
	t.Setenv("ALMA_NODE_GEN_COMPOSE", "1")
	if ComposeEnabled() {
		t.Fatal("ALMA_NODE_GEN_COMPOSE=1 leaves compose on")
	}
	t.Setenv("ALMA_NODE_GEN_COMPOSE", "")
	t.Setenv("ALMA_NODE_GEN_OWNER", "1")
	if ComposeEnabled() {
		t.Fatal("ALMA_NODE_GEN_OWNER=1 leaves compose on")
	}
}

// TestG7dComposeFlags: the env-read flags follow Node's gates, a Gemini
// text model leaves initialActiveTools Node's, and Node's env is the
// child's, not this process's.
func TestG7dComposeFlags(t *testing.T) {
	env := map[string]string{"HOME": "/h", "ALMA_GO_TURN_PROMPT_CACHE": "1", "ALMA_GO_TURN_AI_MODEL": "1"}
	att := jsonx.NewObject()
	att.Set("modelId", "gpt-x")
	att.Set("imageOutput", false)
	q := &Request{Native: &NativeInputs{Getenv: func(k string) string { return env[k] }}, Attempt: att,
		Messages: []any{}, Keys: []string{"Bash"}, ActiveTools: []string{"Bash"}}
	run := func(typ, baseURL string) *Composed {
		c := &Composed{P: &nodebridge.TurnPrepareResponse{Provider: &nodebridge.TurnProvider{Type: typ, BaseURL: baseURL}},
			Owned: map[string]bool{"provider": true}, Not: map[string]string{}}
		composeFlags(q, c)
		return c
	}
	c := run("openai", "")
	if !c.P.PromptCacheInGo || string(c.P.SystemWithCache) != "[]" || !c.P.AIModelInGo || !c.P.UseWireSafeBinaryCompactionEstimate ||
		c.P.CompactionArchive == nil || !c.P.CompactionArchive.Enabled || string(c.P.UIMessagesForCompaction) != "[]" {
		t.Fatalf("openai: %+v", c.P)
	}
	if c := run("azure", ""); c.P.AIModelInGo || !c.Owned["aiModelInGo"] {
		t.Fatal("azure without a base URL is Node's model")
	}
	if c := run("lmstudio", ""); c.P.AIModelInGo {
		t.Fatal("a type Go does not build")
	}
	att.Set("imageOutput", true)
	if c := run("google", ""); c.P.PromptCacheInGo || c.P.ThoughtSignaturesInGo || c.Owned["systemWithCache"] {
		t.Fatal("a Gemini image model without thought signatures in Go keeps the cache Node's")
	}
	env["ALMA_COMPACTION_ARCHIVE"] = "0"
	if c := run("openai", ""); c.P.CompactionArchive.Enabled {
		t.Fatal("ALMA_COMPACTION_ARCHIVE=0")
	}
	// Windows has USERPROFILE and no HOME.
	delete(env, "HOME")
	delete(env, "ALMA_COMPACTION_ARCHIVE")
	env["USERPROFILE"] = "/u"
	if c := run("openai", ""); c.P.CompactionArchive != nil {
		t.Fatal("USERPROFILE is not the home off Windows")
	}
	q.Native.GOOS = "windows"
	if c := run("openai", ""); c.P.CompactionArchive == nil || !c.P.CompactionArchive.Enabled || c.P.CompactionArchive.Root != ArchiveRoot("/u") || !c.Owned["compactionArchive"] {
		t.Fatalf("windows: %+v", c.P.CompactionArchive)
	}
	q.Native.GOOS = ""
	env["HOME"], env["ALMA_COMPACTION_ARCHIVE"] = "/h", "0"

	att.Set("modelId", "gemini-2.5-pro")
	q.ThreadID, q.RetryKnown, q.SkillIDs, q.Memories = "t", true, []string{}, []any{}
	q.TurnID, q.UIMessageID, q.SavedUser, q.Workspace = "turn-1", "ui1", &SavedUserInputs{ID: "u1"}, &WorkspaceInputs{}
	q.Stream, q.Insert = BuildStream(StreamInputs{ModelID: "m", OverflowDir: "/o"}), jsonx.NewObject()
	q.Tail, q.Head = &nodebridge.TurnSystemTail{QuickChat: true}, &Head{SystemPrompt: "sys"}
	if c := Compose(q); c.Owned["initialActiveTools"] || c.Not["initialActiveTools"] == "" {
		t.Fatalf("gemini: owned %v", c.Owned["initialActiveTools"])
	}
	att.Set("modelId", "gpt-x")
	if c := Compose(q); !c.Owned["initialActiveTools"] || c.P.InitialActiveTools == nil || (*c.P.InitialActiveTools)[0] != "Bash" {
		t.Fatalf("initialActiveTools: %q", c.Not["initialActiveTools"])
	}
	// A hand-picked list is cut by gateChosenTools after the keys.
	q.Keys, q.ActiveTools = []string{"Bash", "WebFetch"}, []string{"Bash", "WebFetch", "ToolSearch"}
	q.Chosen = &ChosenGate{Catalog: []string{"Bash", "BashOutput", "WebFetch", "Read"}, ToolKeys: []string{"Bash"}, SkillRequired: []string{}}
	if c := Compose(q); c.Owned["initialActiveTools"] || c.Not["initialActiveTools"] == "" {
		t.Fatalf("chosen, no provider: owned %v", c.Owned["initialActiveTools"])
	}
	if q.Tools != nil || !strings.Contains(q.ToolsWhy, "no provider") {
		t.Fatalf("chosen, no provider: tools %v (%q)", q.Tools, q.ToolsWhy)
	}
	q.Provider = jsonx.NewObject()
	q.Provider.Set("type", "openai")
	if c := Compose(q); c.Owned["initialActiveTools"] || !strings.Contains(c.Not["initialActiveTools"], "artifacts") {
		t.Fatalf("chosen, no row: not %q", c.Not["initialActiveTools"])
	}
	art := true
	q.Artifacts = &art
	c = Compose(q)
	if !c.Owned["initialActiveTools"] || !reflect.DeepEqual(*c.P.InitialActiveTools, []string{"Bash", "Read", "BashOutput"}) {
		t.Fatalf("chosen: %v (%q)", c.P.InitialActiveTools, c.Not["initialActiveTools"])
	}
	if !c.Owned["effectiveToolKeys"] || !reflect.DeepEqual(c.P.EffectiveToolKeys, []string{"Bash"}) {
		t.Fatalf("chosen keys: %v (%q)", c.P.EffectiveToolKeys, c.Not["effectiveToolKeys"])
	}
	// The turn's tools are the gated catalog (no ToolSearch, no WebFetch).
	if !reflect.DeepEqual(q.Tools, []string{"Bash", "BashOutput", "Read"}) || q.ToolsWhy != "" {
		t.Fatalf("chosen tools: %v (%q)", q.Tools, q.ToolsWhy)
	}
	if !reflect.DeepEqual(q.effectiveKeys(), []string{"Bash"}) { // Check's tool keys: Node's, after the gate
		t.Fatalf("chosen effective keys: %v", q.effectiveKeys())
	}
	// No initialActiveTools (no tools): no gate, the catalog as chosen.
	q.ActiveTools = nil
	Compose(q)
	if !reflect.DeepEqual(q.Tools, []string{"Bash", "BashOutput", "WebFetch", "Read"}) {
		t.Fatalf("ungated: %v", q.Tools)
	}
	q.ActiveTools = []string{"Bash", "WebFetch", "ToolSearch"}
	q.Provider.Set("type", "acp")
	if c := Compose(q); c.Owned["initialActiveTools"] || c.Owned["effectiveToolKeys"] {
		t.Fatalf("acp: owned")
	}
	// Inputs Go could not read leave both to Node.
	q.Provider.Set("type", "openai")
	q.ActiveToolsWhy = "picked"
	if c := Compose(q); c.Owned["initialActiveTools"] || c.Not["initialActiveTools"] != "picked" {
		t.Fatalf("picked: owned %v, not %q", c.Owned["initialActiveTools"], c.Not["initialActiveTools"])
	}
	if c := Compose(q); c.Owned["effectiveToolKeys"] {
		t.Fatalf("picked: keys owned")
	}
}

// TestG7dComposeProviderOptions: the request rides the turn_run only when
// Node's gate would hand it to Go's runner.
func TestG7dComposeProviderOptions(t *testing.T) {
	env := map[string]string{"ALMA_GO_TURN_PROVIDER_OPTIONS_IN_RUNNER": "1"}
	block := jsonx.NewObject()
	block.Set("type", "openai")
	block.Set("name", "OpenAI")
	req := jsonx.NewObject()
	req.Set("modelId", "gpt-x")
	req.Set("provider", block)
	req.Set("userProviderOptions", nil)
	q := &Request{ProvOpts: req, Native: &NativeInputs{Getenv: func(k string) string { return env[k] }}}
	run := func() *Composed {
		c := &Composed{P: &nodebridge.TurnPrepareResponse{}, Owned: map[string]bool{}, Not: map[string]string{}}
		composeProviderOptions(q, c)
		return c
	}
	if c := run(); !c.Owned["providerOptionsInGo"] || string(c.P.ProviderOptionsInGo) != string(jsonx.Marshal(req)) {
		t.Fatalf("openai: %v", c.Not)
	}
	user := jsonx.NewObject()
	user.Set("openai", jsonx.NewObject())
	req.Set("userProviderOptions", user)
	if c := run(); c.Owned["providerOptionsInGo"] {
		t.Fatal("the user's providerOptions are Node's")
	}
	req.Set("userProviderOptions", jsonx.NewObject())
	block.Set("type", "openrouter")
	if c := run(); c.Owned["providerOptionsInGo"] {
		t.Fatal("openrouter reads the effort in Node")
	}
	block.Set("type", "openai")
	block.Set("name", " __proto__ .x")
	if c := run(); c.Owned["providerOptionsInGo"] {
		t.Fatal("a __proto__ provider name")
	}
	block.Set("name", "OpenAI")
	env["ALMA_GO_TURN_PROVIDER_OPTIONS_IN_RUNNER"] = ""
	if c := run(); c.Owned["providerOptionsInGo"] {
		t.Fatal("the gate is off")
	}
}

// TestComposeVision: turnVisionInput is the capability read with the
// history, absent when undefined, and Node's while Go could not read it.
func TestComposeVision(t *testing.T) {
	c := &Composed{P: &nodebridge.TurnPrepareResponse{}, Owned: map[string]bool{}, Not: map[string]string{}}
	composeVision(&Request{}, c)
	if c.Owned["turnVisionInput"] || c.Not["turnVisionInput"] != "no history section" {
		t.Fatalf("unread: %+v", c)
	}
	c = &Composed{P: &nodebridge.TurnPrepareResponse{}, Owned: map[string]bool{}, Not: map[string]string{}}
	composeVision(&Request{VisionRead: true, VisionWhy: "no provider row (a plugin or built-in provider)"}, c)
	if c.Owned["turnVisionInput"] {
		t.Fatal("a why owned the key")
	}
	f := false
	c = &Composed{P: &nodebridge.TurnPrepareResponse{}, Owned: map[string]bool{}, Not: map[string]string{}}
	composeVision(&Request{VisionRead: true, Vision: &f}, c)
	if !c.Owned["turnVisionInput"] || c.P.TurnVisionInput == nil || *c.P.TurnVisionInput {
		t.Fatalf("false: %+v", c.P.TurnVisionInput)
	}
	c = &Composed{P: &nodebridge.TurnPrepareResponse{}, Owned: map[string]bool{}, Not: map[string]string{}}
	composeVision(&Request{VisionRead: true}, c)
	if !c.Owned["turnVisionInput"] || c.P.TurnVisionInput != nil {
		t.Fatalf("undefined: %+v", c.P.TurnVisionInput)
	}
}

func TestComposeSummary(t *testing.T) {
	for _, c := range []struct {
		q         Request
		owned     bool
		has, inGo bool
		why       string
	}{
		{Request{}, false, false, false, "no history section"},
		{Request{SummaryRead: true, SummaryWhy: "plugin summary provider"}, false, false, false, "plugin summary provider"},
		{Request{SummaryRead: true}, true, false, false, ""},
		{Request{SummaryRead: true, SummaryHas: true}, true, true, false, ""},
		{Request{SummaryRead: true, SummaryHas: true, SummaryIsTurn: true}, true, true, true, ""},
		{Request{SummaryRead: true, SummaryIsTurn: true}, true, false, false, ""},
	} {
		got := &Composed{P: &nodebridge.TurnPrepareResponse{}, Owned: map[string]bool{}, Not: map[string]string{}}
		composeSummary(&c.q, got)
		for _, k := range []string{"hasSummaryModel", "compactSummaryInGo"} {
			if got.Owned[k] != c.owned || got.Not[k] != c.why {
				t.Errorf("%+v %s: owned %v why %q", c.q, k, got.Owned[k], got.Not[k])
			}
		}
		if got.P.HasSummaryModel != c.has || got.P.CompactSummaryInGo != c.inGo {
			t.Errorf("%+v: has %v inGo %v", c.q, got.P.HasSummaryModel, got.P.CompactSummaryInGo)
		}
	}
}

func newComposed(owned ...string) *Composed {
	c := &Composed{P: &nodebridge.TurnPrepareResponse{}, Owned: map[string]bool{}, Not: map[string]string{}}
	for _, k := range owned {
		c.Owned[k] = true
	}
	return c
}

func outcomeOf(outs []Outcome, k string) (Outcome, bool) {
	for _, o := range outs {
		if o.Part == k {
			return o, true
		}
	}
	return Outcome{}, false
}

// TestG7dComposeClocks: turnStartedAtMs is Go's clock when the entry left
// none and agrees with Node's other clock, as the finalize window's do;
// the window's selections are compared.
func TestG7dComposeClocks(t *testing.T) {
	t.Setenv("ALMA_NODE_GEN_LIFECYCLE", "")
	c := newComposed()
	composeLifecycle(&Request{ThreadID: "t", RetryKnown: true, TurnID: "turn-1", UIMessageID: "ui1",
		SavedUser: &SavedUserInputs{ID: "u1"}, Workspace: &WorkspaceInputs{}, Insert: jsonx.NewObject()}, c)
	if !c.Owned["turnStartedAtMs"] || c.P.TurnStartedAtMs < 1e12 {
		t.Fatalf("turnStartedAtMs: %v %v", c.Owned["turnStartedAtMs"], c.P.TurnStartedAtMs)
	}
	perf, gen := 0.0, 5.0
	sel := json.RawMessage(`{"toolKeys":["Bash"]}`)
	c.P.FinalizeWindow = &nodebridge.TurnFinalizeResponse{PerfOffsetMs: &perf, GenerationRequestedAt: &gen, Selections: sel}
	c.own("finalizeWindow")
	nperf, ngen := 812.25, 9999.5
	node := &nodebridge.TurnPrepareResponse{TurnStartedAtMs: 1, FinalizeWindow: &nodebridge.TurnFinalizeResponse{PerfOffsetMs: &nperf, GenerationRequestedAt: &ngen, Selections: sel}}
	b, _ := json.Marshal(node)
	outs := CompareCompose(c, b)
	for _, k := range []string{"turnStartedAtMs", "finalizeWindow"} {
		if o, _ := outcomeOf(outs, k); !o.Agrees {
			t.Fatalf("%s: %+v", k, o)
		}
	}
	node.FinalizeWindow.Selections = json.RawMessage(`{"toolKeys":["Read"]}`)
	b, _ = json.Marshal(node)
	if o, _ := outcomeOf(CompareCompose(c, b), "finalizeWindow"); o.Agrees || o.Why != "" {
		t.Fatalf("selections not compared: %+v", o)
	}
}

// TestG7dComposeFinalizeWindow: sent only with Node's stop gate Go's, its
// selections postGenSelections over the composed keys.
func TestG7dComposeFinalizeWindow(t *testing.T) {
	env := map[string]string{}
	q := &Request{Native: &NativeInputs{Getenv: func(k string) string { return env[k] }}, Auto: true, Memories: []any{}}
	run := func() *Composed {
		c := newComposed("effectiveToolKeys", "effectiveSkillIds", "usedMemories")
		c.P.EffectiveToolKeys, c.P.EffectiveSkillIDs = []string{"Bash"}, []string{}
		composeFinalizeWindow(q, c)
		return c
	}
	if c := run(); c.Owned["finalizeWindow"] || c.P.FinalizeWindow != nil {
		t.Fatal("no stop gate: Node finalizes")
	}
	env["ALMA_GO_TURN_STOP_GATE_URL"] = "http://x"
	if c := run(); c.Owned["finalizeWindow"] {
		t.Fatal("no bridge secret: Node has no stop gate")
	}
	env["ALMA_GO_BRIDGE_SECRET"] = "s"
	c := run()
	if !c.Owned["finalizeWindow"] || c.P.FinalizeWindow == nil {
		t.Fatalf("stop gate: %q", c.Not["finalizeWindow"])
	}
	want := jsonx.Marshal(BuildSelections([]string{"Bash"}, true, []string{}, func(string) string { return "" }, []any{}))
	if string(c.P.FinalizeWindow.Selections) != string(want) || *c.P.FinalizeWindow.PerfOffsetMs != 0 || c.P.FinalizeWindow.Aborted {
		t.Fatalf("window: %s", jsonx.Marshal(c.P.FinalizeWindow))
	}
	c = newComposed("effectiveToolKeys", "usedMemories")
	composeFinalizeWindow(q, c)
	if c.Owned["finalizeWindow"] {
		t.Fatal("skills not composed")
	}
}

// TestG7dComposeOverhead: compactOverheadForWire over Go's tools.
func TestG7dComposeOverhead(t *testing.T) {
	env := map[string]string{"ALMA_GO_BRIDGE_SECRET": "s", "ALMA_GO_TURN_SYSTEM_PROMPT_IN_RUNNER": "1"}
	q := &Request{Head: &Head{SystemPrompt: "hello world"}, Tools: []string{"Bash", "Read"}, Native: &NativeInputs{Getenv: func(k string) string { return env[k] }}}
	c := newComposed("tools", "systemPrompt", "systemTailInGo", "initialActiveTools", "promptCacheInGo")
	c.P.Tools = []nodebridge.TurnTool{{Name: "Bash", Builtin: "Bash"}, {Name: "Read", Builtin: "Read"}}
	c.P.SystemTailInGo, c.P.PromptCacheInGo = &nodebridge.TurnSystemTail{}, true
	composeOverhead(q, c)
	if !c.Owned["compactOverhead"] {
		t.Fatalf("not composed: %q", c.Not["compactOverhead"])
	}
	tdt, _ := ToolDefinitionTokens(c.P.Tools, nil)
	o := c.P.CompactOverhead
	sys := float64(acpsession.EstimateTokens("hello world"))
	if o.SystemPromptTokens != sys || *o.Remembered != sys+tdt || len(*o.Tools) != 2 || (*o.Tools)[1][0] != "Read" {
		t.Fatalf("overhead: %s", jsonx.Marshal(o))
	}
	env["ALMA_GO_TURN_SYSTEM_PROMPT_IN_RUNNER"] = ""
	c = newComposed("tools", "systemPrompt", "systemTailInGo", "initialActiveTools", "promptCacheInGo")
	c.P.Tools = []nodebridge.TurnTool{{Name: "Bash", Builtin: "Bash"}, {Name: "Read", Builtin: "Read"}}
	c.P.SystemTailInGo, c.P.PromptCacheInGo = &nodebridge.TurnSystemTail{}, true
	composeOverhead(q, c)
	if c.Owned["compactOverhead"] {
		t.Fatal("the system tail is Node's (its gate off)")
	}
}

// TestG7dComposeThinkingLedger: with the tail and history Go's, a history
// with no signature has an empty ledger; one with signatures is Node's
// while a Node process runs (G334: empty with none).
func TestG7dComposeThinkingLedger(t *testing.T) {
	part := jsonx.NewObject()
	part.Set("type", "reasoning")
	msg := jsonx.NewObject()
	msg.Set("parts", []any{part})
	env := map[string]string{"ALMA_GO_BRIDGE_SECRET": "s", "ALMA_GO_TURN_SYSTEM_PROMPT_IN_RUNNER": "1"}
	q := &Request{Messages: []any{msg}, Head: &Head{SystemPrompt: "sys"}, Native: &NativeInputs{Getenv: func(k string) string { return env[k] }}}
	run := func(owned ...string) *Composed {
		c := newComposed(append(owned, "promptCacheInGo", "systemPrompt")...)
		c.P.SystemTailInGo, c.P.PromptCacheInGo = &nodebridge.TurnSystemTail{}, true
		composeThinkingLedger(q, c)
		return c
	}
	c := run("systemTailInGo", "historyInGo", "uiMessagesForCompaction")
	if !c.Owned["thinkingLedger"] || string(jsonx.Marshal(c.P.ThinkingLedger)) != `{"invalid":[],"recorded":{}}` {
		t.Fatalf("empty: %q %s", c.Not["thinkingLedger"], jsonx.Marshal(c.P.ThinkingLedger))
	}
	if c := run("systemTailInGo", "uiMessagesForCompaction"); c.Owned["thinkingLedger"] {
		t.Fatal("Node's history")
	}
	env["ALMA_GO_TURN_SYSTEM_PROMPT_IN_RUNNER"] = ""
	if c := run("systemTailInGo", "historyInGo", "uiMessagesForCompaction"); c.Owned["thinkingLedger"] {
		t.Fatal("Node keeps the tail: staleThinkingSignatures")
	}
	env["ALMA_GO_TURN_SYSTEM_PROMPT_IN_RUNNER"] = "1"
	a := jsonx.NewObject()
	a.Set("signature", "sig1")
	po := jsonx.NewObject()
	po.Set("anthropic", a)
	part.Set("providerMetadata", po)
	if c := run("systemTailInGo", "historyInGo", "uiMessagesForCompaction"); c.Owned["thinkingLedger"] || c.Not["thinkingLedger"] != "Node's in-memory ledger" {
		t.Fatalf("signed: %q", c.Not["thinkingLedger"])
	}
	// G334: with no Node process, the ledger a woken Node would answer is empty.
	q.NodeLedgerGone = true
	if c := run("systemTailInGo", "historyInGo", "uiMessagesForCompaction"); !c.Owned["thinkingLedger"] || string(jsonx.Marshal(c.P.ThinkingLedger)) != `{"invalid":[],"recorded":{}}` {
		t.Fatalf("signed, Node down: %q", c.Not["thinkingLedger"])
	}
	env["ALMA_NODE_IDLE_THINKING"] = "1"
	if c := run("systemTailInGo", "historyInGo", "uiMessagesForCompaction"); c.Owned["thinkingLedger"] {
		t.Fatal("signed, Node down, kill switch")
	}
	env["ALMA_NODE_IDLE_THINKING"] = ""
	if c := run("systemTailInGo", "uiMessagesForCompaction"); c.Owned["thinkingLedger"] {
		t.Fatal("signed, Node down, Node's history")
	}
	q.NodeLedgerGone = false
	if got := UIThinkingSignatures(q.Messages); len(got) != 1 || got[0] != "sig1" {
		t.Fatalf("signatures: %v", got)
	}
}

func historyMsg(parts ...*jsonx.Object) *jsonx.Object {
	m := jsonx.NewObject()
	m.Set("role", "assistant")
	l := make([]any, len(parts))
	for i, p := range parts {
		l[i] = p
	}
	m.Set("parts", l)
	return m
}

func historyPart(typ string) *jsonx.Object {
	p := jsonx.NewObject()
	p.Set("type", typ)
	return p
}

// TestG7dComposeHistory: historyInGo is turnHistoryWire's wire behind
// Node's gates, modelMessages [] and providerOptions {} with it.
func TestG7dComposeHistory(t *testing.T) {
	env := map[string]string{"ALMA_GO_BRIDGE_SECRET": "s", "ALMA_GO_TURN_HISTORY_IN_RUNNER": "1",
		"ALMA_GO_TURN_PROVIDER_OPTIONS_IN_RUNNER": "1", "ALMA_GO_TURN_CONTEXTS": "1", "ALMA_GO_TURN_PROMPT_CACHE": "1"}
	msgs := []any{historyMsg(historyPart("text"), historyPart("tool-Read"), historyPart("tool-Bash"), historyPart("tool-Read"), historyPart("tool-Gone"))}
	q := &Request{Native: &NativeInputs{Getenv: func(k string) string { return env[k] }}, Tail: &nodebridge.TurnSystemTail{},
		Messages: msgs, Tools: []string{"Bash", "Read", "BrowserScreenshot"}, GalleryDir: "/d/gallery_cache"}
	vision := false
	run := func() *Composed {
		c := newComposed("tools", "providerOptionsInGo", "turnContexts", "promptCacheInGo", "turnVisionInput")
		c.P.PromptCacheInGo, c.P.TurnVisionInput = true, &vision
		composeHistory(q, c)
		return c
	}
	c := run()
	w := jsonx.NewObject()
	w.Set("messages", msgs)
	w.Set("readTools", []any{"Read"})
	w.Set("visionInput", false)
	w.Set("galleryCacheDir", "/d/gallery_cache")
	if !c.Owned["historyInGo"] || string(c.P.HistoryInGo) != string(jsonx.Marshal(w)) {
		t.Fatalf("wire: %q %s", c.Not["historyInGo"], c.P.HistoryInGo)
	}
	if !c.Owned["modelMessages"] || string(c.P.ModelMessages) != "[]" || !c.Owned["providerOptions"] || string(c.P.ProviderOptions) != "{}" {
		t.Fatalf("modelMessages %s providerOptions %s", c.P.ModelMessages, c.P.ProviderOptions)
	}
	if !reflect.DeepEqual(c.readTools, []string{"Read"}) {
		t.Fatalf("readTools: %v", c.readTools)
	}

	notComposed := func(name string) {
		t.Helper()
		if c := run(); c.Owned["historyInGo"] || c.Owned["modelMessages"] || c.Not["historyInGo"] == "" {
			t.Fatalf("%s: composed", name)
		}
	}
	vision = true
	notComposed("a Read replay with vision")
	// G214 (R4b): with Go's image steps on, the offload's inputs ride along.
	env["ALMA_GO_TURN_HISTORY_IMAGES"] = "1"
	notComposed("the offload's inputs not read")
	at := 16
	q.ImageOffloadAt, q.AttachmentsDir = &at, "/d/attachments"
	w.Set("visionInput", true)
	w.Set("imageOffloadAt", 16.0)
	w.Set("attachmentsDir", "/d/attachments")
	if c := run(); !c.Owned["historyInGo"] || string(c.P.HistoryInGo) != string(jsonx.Marshal(w)) {
		t.Fatalf("images wire: %q %s", c.Not["historyInGo"], c.P.HistoryInGo)
	}
	vision = false
	if c := run(); !c.Owned["historyInGo"] || strings.Contains(string(c.P.HistoryInGo), "imageOffloadAt") {
		t.Fatalf("no vision, no offload inputs: %s", c.P.HistoryInGo)
	}
	env["ALMA_GO_TURN_HISTORY_IMAGES"] = ""
	q.ImageOffloadAt, q.AttachmentsDir = nil, ""
	// G212: with the recorder on, the activity part rides in the turn
	// contexts Go composed (owned here): the history is Go's too.
	q.Tail.Activity = true
	if c := run(); !c.Owned["historyInGo"] || !c.Owned["modelMessages"] {
		t.Fatalf("the activity recorder: %q", c.Not["historyInGo"])
	}
	q.Tail.Activity = false
	env["ALMA_GO_TURN_CONTEXTS"] = ""
	notComposed("a gate off")
	env["ALMA_GO_TURN_CONTEXTS"] = "1"
	env["ALMA_GO_BRIDGE_SECRET"] = ""
	notComposed("no bridge secret")
	env["ALMA_GO_BRIDGE_SECRET"] = "s"
	q.Messages = append(msgs, historyMsg(historyPart("tool-BrowserScreenshot")))
	notComposed("a BrowserScreenshot replay with Go's image steps off")
	q.Messages = append(msgs, historyMsg(historyPart("file")))
	notComposed("a file part")
	q.Messages = append(msgs, "not an object")
	notComposed("a malformed message")
	q.Messages = msgs
	q.GalleryDir = ""
	notComposed("no data dir")
	q.GalleryDir = "/d/gallery_cache"
	c = newComposed("tools", "turnContexts", "promptCacheInGo", "turnVisionInput")
	c.P.PromptCacheInGo = true
	composeHistory(q, c)
	if c.Owned["historyInGo"] || c.Owned["providerOptions"] {
		t.Fatal("Node's provider options")
	}
	// No Read replayed: readTools [] and the vision input may be true.
	q.Messages = []any{historyMsg(historyPart("tool-Bash"))}
	vision = true
	if c := run(); !c.Owned["historyInGo"] || !strings.Contains(string(c.P.HistoryInGo), `"readTools":[],"visionInput":true`) {
		t.Fatalf("no Read: %q %s", c.Not["historyInGo"], c.P.HistoryInGo)
	}
}

// TestG7dComposePresend: presendInGo's gates, and the compose shadow's
// build leaves Go's wire state unseeded.
func TestG7dComposePresend(t *testing.T) {
	env := map[string]string{"ALMA_GO_BRIDGE_SECRET": "s", "ALMA_GO_TURN_PRESEND_COMPACT_IN_RUNNER": "1",
		"ALMA_GO_TURN_SYSTEM_PROMPT_IN_RUNNER": "1", "ALMA_GO_TURNS": "1",
		"ALMA_GO_TURN_COMPACT_DECIDE_URL": "http://d", "ALMA_GO_COMPACT_PERSIST_URL": "http://p"}
	settings := jsonx.NewObject()
	settings.Set("enabled", true)
	win := 1000.0
	summary := jsonx.NewObject()
	q := &Request{ThreadID: "presend-seedless", Native: &NativeInputs{Getenv: func(k string) string { return env[k] }},
		Compact: &Compact{Settings: settings, Window: &win}, Head: &Head{SystemPrompt: "sys"}, Tools: []string{"Bash"},
		Presend: &PresendInputs{Rows: []any{}, Model: "m", Summary: summary}, Entered: &nodebridge.TurnEnteredFacts{}}
	run := func(owned ...string) *Composed {
		c := newComposed(append(owned, "initialActiveTools")...)
		c.P.Tools = []nodebridge.TurnTool{{Name: "Bash", Builtin: "Bash"}}
		composePresend(q, c)
		return c
	}
	c := run("historyInGo")
	if !c.Owned["presendInGo"] || len(c.P.PresendInGo) == 0 {
		t.Fatalf("presend: %q", c.Not["presendInGo"])
	}
	wireStates.Lock()
	_, seeded := wireStates.m["presend-seedless"]
	wireStates.Unlock()
	if seeded {
		t.Fatal("the compose shadow left a wire state entry")
	}
	if !seedWireState("presend-seedless", nil, 2.0, nil) {
		t.Fatal("Node's decide could not seed after the shadow")
	}
	if c := run(); c.Owned["presendInGo"] {
		t.Fatal("Node's history")
	}
	c = run("historyInGo")
	c2 := newComposed("historyInGo", "initialActiveTools")
	c2.readTools = []string{"Read"}
	composePresend(q, c2)
	if c2.Owned["presendInGo"] {
		t.Fatal("a Read replay")
	}
	// G215: with ALMA_GO_TURN_PRESEND_READ the runner compacts it too.
	env["ALMA_GO_TURN_PRESEND_READ"] = "1"
	c2 = newComposed("historyInGo", "initialActiveTools")
	c2.P.Tools = []nodebridge.TurnTool{{Name: "Bash", Builtin: "Bash"}}
	c2.readTools = []string{"Read"}
	composePresend(q, c2)
	if !c2.Owned["presendInGo"] {
		t.Fatalf("a Read replay, G215 on: %q", c2.Not["presendInGo"])
	}
	// G216: an MCP replay likewise (only Go's compose has one: G35).
	c2 = newComposed("historyInGo", "initialActiveTools")
	c2.P.Tools = []nodebridge.TurnTool{{Name: "Bash", Builtin: "Bash"}}
	c2.mcpTools = []string{"mcp__s__shot"}
	composePresend(q, c2)
	if !c2.Owned["presendInGo"] {
		t.Fatalf("an MCP replay, G216 on: %q", c2.Not["presendInGo"])
	}
	// G269: a screenshot replay likewise.
	c2 = newComposed("historyInGo", "initialActiveTools")
	c2.P.Tools = []nodebridge.TurnTool{{Name: "Bash", Builtin: "Bash"}}
	c2.shotTools = []string{"ChromeRelayScreenshot"}
	composePresend(q, c2)
	if !c2.Owned["presendInGo"] {
		t.Fatalf("a screenshot replay, G215 on: %q", c2.Not["presendInGo"])
	}
	// G333: a history with files too; ALMA_NODE_PRESEND_FILES=1 keeps it Node's.
	c2 = newComposed("historyInGo", "initialActiveTools")
	c2.P.Tools = []nodebridge.TurnTool{{Name: "Bash", Builtin: "Bash"}}
	c2.historyFiles = true
	composePresend(q, c2)
	if !c2.Owned["presendInGo"] {
		t.Fatalf("a history with files: %q", c2.Not["presendInGo"])
	}
	env["ALMA_NODE_PRESEND_FILES"] = "1"
	c2 = newComposed("historyInGo", "initialActiveTools")
	c2.historyFiles = true
	composePresend(q, c2)
	if c2.Owned["presendInGo"] || !strings.Contains(c2.Not["presendInGo"], "files") {
		t.Fatalf("a history with files, kill switch: %q", c2.Not["presendInGo"])
	}
	env["ALMA_NODE_PRESEND_FILES"] = ""
	env["ALMA_GO_TURN_PRESEND_READ"] = ""
	c2 = newComposed("historyInGo", "initialActiveTools")
	c2.shotTools = []string{"ChromeRelayScreenshot"}
	composePresend(q, c2)
	if c2.Owned["presendInGo"] || !strings.Contains(c2.Not["presendInGo"], "screenshot") {
		t.Fatalf("a screenshot replay, off: %q", c2.Not["presendInGo"])
	}
	c2 = newComposed("historyInGo", "initialActiveTools")
	c2.mcpTools = []string{"mcp__s__shot"}
	composePresend(q, c2)
	if c2.Owned["presendInGo"] || !strings.Contains(c2.Not["presendInGo"], "MCP") {
		t.Fatalf("an MCP replay, off: %q", c2.Not["presendInGo"])
	}
	q.Entered = nil
	if c := run("historyInGo"); c.Owned["presendInGo"] {
		t.Fatal("not a send Go entered")
	}
	q.Entered = &nodebridge.TurnEnteredFacts{}
	env["ALMA_NODE_COMPACT"] = "1"
	if c := run("historyInGo"); c.Owned["presendInGo"] {
		t.Fatal("ALMA_NODE_COMPACT=1")
	}
	env["ALMA_NODE_COMPACT"] = ""
	q.Presend.Summary = nil
	if c := run("historyInGo"); c.Owned["presendInGo"] {
		t.Fatal("no summary model")
	}
	// Auto compaction off: prepare has no pre-send wire.
	settings.Set("enabled", false)
	if c := run(); !c.Owned["presendInGo"] || c.P.PresendInGo != nil {
		t.Fatal("auto compact off")
	}
}

// toolDefinitionTokens prices the active tools only, so the pre-send wire
// is Go's only when initialActiveTools is: a nil list would price every
// tool (a Gemini text model's 18533-token gap on the wide set).
func TestG7dComposePresendActiveTools(t *testing.T) {
	env := map[string]string{"ALMA_GO_BRIDGE_SECRET": "s", "ALMA_GO_TURN_PRESEND_COMPACT_IN_RUNNER": "1",
		"ALMA_GO_TURN_SYSTEM_PROMPT_IN_RUNNER": "1", "ALMA_GO_TURNS": "1",
		"ALMA_GO_TURN_COMPACT_DECIDE_URL": "http://d", "ALMA_GO_COMPACT_PERSIST_URL": "http://p"}
	settings := jsonx.NewObject()
	settings.Set("enabled", true)
	win := 100000.0
	q := &Request{ThreadID: "presend-active", Native: &NativeInputs{Getenv: func(k string) string { return env[k] }},
		Compact: &Compact{Settings: settings, Window: &win}, Head: &Head{SystemPrompt: "sys"}, Tools: []string{"Bash", "Read"},
		Presend: &PresendInputs{Rows: []any{}, Model: "m", Summary: jsonx.NewObject()}, Entered: &nodebridge.TurnEnteredFacts{}}
	tools := []nodebridge.TurnTool{{Name: "Bash", Builtin: "Bash"}, {Name: "Read", Builtin: "Read"}}
	run := func(c *Composed, active *[]string) *Composed {
		c.P.Tools = tools
		c.P.InitialActiveTools = active
		composePresend(q, c)
		return c
	}
	c := run(newComposed("historyInGo"), nil)
	if c.Owned["presendInGo"] || c.P.PresendInGo != nil || c.Not["presendInGo"] != "the active tools are Node's" {
		t.Fatalf("Node's active tools: owned %v, why %q", c.Owned["presendInGo"], c.Not["presendInGo"])
	}
	c = newComposed("historyInGo")
	c.Not["initialActiveTools"] = "a Gemini text model's AttemptCompletion is Node's"
	if run(c, nil); c.Owned["presendInGo"] || c.Not["presendInGo"] != c.Not["initialActiveTools"] {
		t.Fatalf("the active tools' why: %q", c.Not["presendInGo"])
	}
	active := []string{"Bash"}
	c = run(newComposed("historyInGo", "initialActiveTools"), &active)
	if !c.Owned["presendInGo"] || len(c.P.PresendInGo) == 0 {
		t.Fatalf("Go's active tools: %q", c.Not["presendInGo"])
	}
	var w struct {
		Decide struct {
			ToolDefinitionTokens float64 `json:"toolDefinitionTokens"`
			FixedOverheadTokens  float64 `json:"fixedOverheadTokens"`
		} `json:"decide"`
	}
	if err := json.Unmarshal(c.P.PresendInGo, &w); err != nil {
		t.Fatal(err)
	}
	want, why := ToolDefinitionTokens(tools, &active)
	all, _ := ToolDefinitionTokens(tools, nil)
	if why != "" || want <= 0 || want >= all {
		t.Fatalf("pricing: active %v, all %v, why %q", want, all, why)
	}
	if w.Decide.ToolDefinitionTokens != want || w.Decide.FixedOverheadTokens <= want {
		t.Fatalf("priced %v (fixed %v), want the active tools' %v (all: %v)", w.Decide.ToolDefinitionTokens, w.Decide.FixedOverheadTokens, want, all)
	}
}

// TestG7dComposeLate: the blocks tied to Node's process are left out of
// both sides' nativeTools, and with bash late the Bash kinds' native tags.
func TestG7dComposeLate(t *testing.T) {
	node := []byte(`{"root":"/w","bash":{"cliDir":"/x"},"runScript":{"source":"chat","ptc":{"a":1}},"task":{"store":true,"setup":{"b":2}},"web":{}}`)
	gob := []byte(`{"root":"/w","runScript":{"source":"chat"},"task":{"store":true},"web":{}}`)
	late := []string{"bash", "ptc", "task setup"}
	if a, b := composeLate(late, "nativeTools", node), composeLate(late, "nativeTools", gob); string(a) != string(b) {
		t.Fatalf("nativeTools:\n%s\n%s", a, b)
	}
	if a, b := composeLate([]string{"ptc"}, "nativeTools", node), composeLate([]string{"ptc"}, "nativeTools", gob); string(a) == string(b) {
		t.Fatal("bash dropped while only ptc is late")
	}
	nt := []byte(`[{"name":"Bash","native":{"kind":"bash"}},{"name":"Read","native":{"kind":"read"}},{"name":"KillShell","native":{"kind":"killShell"}}]`)
	gt := []byte(`[{"name":"Bash"},{"name":"Read","native":{"kind":"read"}},{"name":"KillShell"}]`)
	if a, b := composeLate(late, "tools", nt), composeLate(late, "tools", gt); string(a) != string(b) {
		t.Fatalf("tools:\n%s\n%s", a, b)
	}
	if a, b := composeLate([]string{"ptc"}, "tools", nt), composeLate([]string{"ptc"}, "tools", gt); string(a) == string(b) {
		t.Fatal("tags dropped without bash late")
	}
	if !lateBlocks["bash"] || lateBlocks["skills"] || lateBlocks["remote"] {
		t.Fatal("late blocks")
	}
}

// TestG7dComposePresendRewrite: with the pre-send compaction Node's, a
// turn Go decides compacts (or cannot decide) leaves the history keys
// Node's (prepare saves the compacted messages); one that does not compact,
// or a pre-send compaction Go runs, keeps them Go's.
func TestG7dComposePresendRewrite(t *testing.T) {
	env := map[string]string{"ALMA_GO_BRIDGE_SECRET": "s", "ALMA_GO_TURN_PRESEND_COMPACT_IN_RUNNER": "1",
		"ALMA_GO_TURN_SYSTEM_PROMPT_IN_RUNNER": "1", "ALMA_GO_TURNS": "1",
		"ALMA_GO_TURN_COMPACT_DECIDE_URL": "http://d", "ALMA_GO_COMPACT_PERSIST_URL": "http://p"}
	settings := jsonx.NewObject()
	settings.Set("enabled", true)
	win := 1000.0
	msgs := []any{map[string]any{"id": "u1", "role": "user", "parts": []any{}}}
	q := &Request{ThreadID: "presend-rewrite", Native: &NativeInputs{Getenv: func(k string) string { return env[k] }},
		Compact: &Compact{Settings: settings, Window: &win}, Head: &Head{SystemPrompt: "sys"}, Tools: []string{"Bash"},
		Presend: &PresendInputs{Rows: []any{}, Model: "m", Summary: jsonx.NewObject()}, Entered: &nodebridge.TurnEnteredFacts{},
		Messages: msgs}
	prev := PresendDecide
	t.Cleanup(func() { PresendDecide = prev })
	var got *jsonx.Object
	decide := func(should bool, err error) func(*jsonx.Object) (bool, error) {
		return func(in *jsonx.Object) (bool, error) { got = in; return should, err }
	}
	run := func() *Composed {
		c := newComposed("historyInGo", "initialActiveTools", "uiMessagesForCompaction", "modelMessages", "turnContexts")
		c.P.Tools = []nodebridge.TurnTool{{Name: "Bash", Builtin: "Bash"}}
		composePresend(q, c)
		composePresendRewrite(q, c)
		return c
	}
	env["ALMA_NODE_COMPACT"] = "1" // Node runs the pre-send compaction
	PresendDecide = decide(true, nil)
	c := run()
	for _, k := range presendHistoryKeys {
		if c.Owned[k] || c.Not[k] != "Node's pre-send compaction compacts the history" {
			t.Fatalf("%s: owned %v, why %q", k, c.Owned[k], c.Not[k])
		}
	}
	if got == nil || got.Val("threadId") != "presend-rewrite" || len(got.Val("messages").([]any)) != 1 {
		t.Fatalf("decide input: %v", got)
	}
	PresendDecide = decide(false, nil)
	if c := run(); !c.Owned["uiMessagesForCompaction"] || !c.Owned["historyInGo"] {
		t.Fatalf("no compaction: %q", c.Not["uiMessagesForCompaction"])
	}
	PresendDecide = decide(false, errors.New("fallback"))
	if c := run(); c.Owned["uiMessagesForCompaction"] || !strings.Contains(c.Not["uiMessagesForCompaction"], "Go cannot decide") {
		t.Fatalf("undecided: %q", c.Not["uiMessagesForCompaction"])
	}
	PresendDecide = nil
	if c := run(); c.Owned["uiMessagesForCompaction"] {
		t.Fatal("no decide in Go")
	}
	// Go's runner compacts later: prepare keeps the history.
	env["ALMA_NODE_COMPACT"] = ""
	PresendDecide = decide(true, nil)
	if c := run(); !c.Owned["presendInGo"] || !c.Owned["uiMessagesForCompaction"] {
		t.Fatalf("Go's pre-send: %q %q", c.Not["presendInGo"], c.Not["uiMessagesForCompaction"])
	}
	// Auto compaction off: none to rewrite.
	settings.Set("enabled", false)
	env["ALMA_NODE_COMPACT"] = "1"
	if c := run(); !c.Owned["uiMessagesForCompaction"] {
		t.Fatal("auto compact off")
	}
}

// Auto tool selection: stickyTools is the turn's toolKeys having __auto__,
// composed with the keys.
func TestComposeStickyTools(t *testing.T) {
	q := &Request{Keys: []string{"Bash"}, Auto: true, SkillIDs: []string{}, Memories: []any{}}
	c := newComposed()
	composeSelections(q, c)
	if !c.Owned["stickyTools"] || !c.P.StickyTools {
		t.Fatalf("auto: %v %q", c.P.StickyTools, c.Not["stickyTools"])
	}
	q.Auto = false
	c = newComposed()
	composeSelections(q, c)
	if !c.Owned["stickyTools"] || c.P.StickyTools || strings.Contains(string(mustMarshal(c.P)), "stickyTools") {
		t.Fatalf("picked: %v", c.P.StickyTools)
	}
	q.Keys, q.KeysWhy = nil, "no keys answer"
	c = newComposed()
	composeSelections(q, c)
	if c.Owned["stickyTools"] || c.Not["stickyTools"] != "no keys answer" {
		t.Fatalf("no keys: %q", c.Not["stickyTools"])
	}
}
