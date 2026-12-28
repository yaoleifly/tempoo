package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestTkNonTerminalAndAsyncLaunchOutput(t *testing.T) {
	for _, st := range []string{"created", "resumed", "running", "async_launched", "queued", "pending", "in_progress"} {
		if !tkNonTerminal(st) {
			t.Errorf("tkNonTerminal(%q) = false, want true", st)
		}
	}
	for _, st := range []string{"completed", "failed", "error", "cancelled", "stopped", "not_found", ""} {
		if tkNonTerminal(st) {
			t.Errorf("tkNonTerminal(%q) = true, want false", st)
		}
	}

	asyncPayloads := []string{
		`"Async agent launched successfully.\nagentId: abc"`,
		`[{"type":"text","text":"Async agent launched successfully."}]`,
		`[{"type":"content","content":{"type":"text","text":"Async agent launched successfully."}}]`,
		`{"isAsync":true,"agentId":"abc"}`,
		`{"status":"async_launched","agentId":"abc"}`,
		`{"content":[{"type":"text","text":"Async agent launched successfully."}]}`,
		`{"message":"Async agent launched"}`,
	}
	for _, raw := range asyncPayloads {
		if !tkIsAsyncLaunchOutput(json.RawMessage(raw)) {
			t.Errorf("tkIsAsyncLaunchOutput(%s) = false, want true", raw)
		}
	}

	nonAsyncPayloads := []string{
		`""`,
		`"All tests passed."`,
		`{"status":"completed","result":"Async agent launched successfully."}`,
		`{"status":"failed","error":"boom"}`,
		`{"result":"finished cleanly"}`,
		`[{"type":"text","text":"final answer"}]`,
	}
	for _, raw := range nonAsyncPayloads {
		if tkIsAsyncLaunchOutput(json.RawMessage(raw)) {
			t.Errorf("tkIsAsyncLaunchOutput(%s) = true, want false", raw)
		}
	}
}

func TestTkTaskBlockNoPrematureCompletedFlash(t *testing.T) {
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage("en") })

	mkPart := func(raw string) api.Part {
		var p api.Part
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	renderBadge := func(a *App, m *api.Message, pt *api.Part) []string {
		tt := ui.NewTester(func(c *ui.Context) {
			a.tkTaskBlock(c, theme.Light(), m, pt, "")
		}, 600, 320)
		tt.Frame()
		return tt.Texts()
	}
	hasText := func(texts []string, want string) bool {
		for _, s := range texts {
			if s == want {
				return true
			}
		}
		return false
	}

	// 1. ACP async launch detected from output payload even when asyncAgentLaunched flag is absent.
	a, ts := liveApp()
	a.generating["t1"] = true
	pt := mkPart(`{"type":"tool-Task","toolCallId":"call-async-1","state":"output-available","input":{"description":"Explore repo"},"output":[{"type":"text","text":"Async agent launched successfully.\nagentId: a1"}]}`)
	m := api.Message{
		ID:        "t1--m1",
		ThreadID:  "t1",
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
		Message:   api.UIMessage{ID: "m1", Role: "assistant", Parts: []api.Part{pt}},
	}
	ts.data.Messages = []api.Message{m}

	texts := renderBadge(a, &ts.data.Messages[0], &ts.data.Messages[0].Message.Parts[0])
	if hasText(texts, "Completed") || !hasText(texts, "Running") {
		t.Fatalf("streaming ACP async task flashed wrong badge: %v", texts)
	}
	// Open with nothing to draw, it says so (Discord: manyu).
	const nothing = "Nothing written yet"
	if !hasText(texts, nothing) {
		t.Fatalf("an open card with no steps yet is blank: %v", texts)
	}

	// 2. Right after parent turn stops streaming, while TkSubagentRun poll is in-flight
	// (sr.run == nil, polling == true) and fresh/just-live, must stay Running (never Completed).
	a.generating["t1"] = false
	a.tk.subRuns = map[string]*tkSubRun{
		"call-async-1": {polling: true, seen: time.Now()},
	}
	texts = renderBadge(a, &ts.data.Messages[0], &ts.data.Messages[0].Message.Parts[0])
	if hasText(texts, "Completed") || !hasText(texts, "Running") {
		t.Fatalf("post-turn in-flight poll flashed Completed: %v", texts)
	}

	// 3. Poll returns Found=true, Finished=false with 0 parts so far: must stay Running.
	a.tk.subRuns["call-async-1"].run = &api.TkSubagentRun{Found: true, Finished: false, Parts: nil}
	texts = renderBadge(a, &ts.data.Messages[0], &ts.data.Messages[0].Message.Parts[0])
	if hasText(texts, "Completed") || !hasText(texts, "Running") {
		t.Fatalf("empty unfinished subagent run flashed Completed: %v", texts)
	}
	if !hasText(texts, nothing) {
		t.Fatalf("a run with no parts yet is blank: %v", texts)
	}

	// 4. Poll returns Parts while unfinished -> Streaming.
	a.tk.subRuns["call-async-1"].run = &api.TkSubagentRun{
		Found:    true,
		Finished: false,
		Parts:    []api.Part{{Type: "text", Text: "Investigating..."}},
	}
	texts = renderBadge(a, &ts.data.Messages[0], &ts.data.Messages[0].Message.Parts[0])
	if hasText(texts, "Completed") || !hasText(texts, "Streaming") {
		t.Fatalf("active subagent run with parts should show Streaming: %v", texts)
	}
	if hasText(texts, nothing) {
		t.Fatalf("a run with parts says it has none: %v", texts)
	}

	// 5. Poll returns Finished=true -> Completed.
	a.tk.subRuns["call-async-1"].run = &api.TkSubagentRun{
		Found:    true,
		Finished: true,
		Parts:    []api.Part{{Type: "text", Text: "Done."}},
	}
	texts = renderBadge(a, &ts.data.Messages[0], &ts.data.Messages[0].Message.Parts[0])
	if !hasText(texts, "Completed") {
		t.Fatalf("finished subagent run should show Completed: %v", texts)
	}

	// 6. Old historical async task (created yesterday, never seen live) with nil run does NOT spin.
	aOld, tsOld := liveApp()
	ptOld := mkPart(`{"type":"tool-Task","toolCallId":"call-old","state":"output-available","asyncAgentLaunched":true,"input":{"description":"Old job"},"output":"Async agent launched successfully."}`)
	mOld := api.Message{
		ID:        "t1--mold",
		ThreadID:  "t1",
		CreatedAt: time.Now().Add(-24 * time.Hour).UTC().Format(time.RFC3339Nano),
		Message:   api.UIMessage{ID: "mold", Role: "assistant", Parts: []api.Part{ptOld}},
	}
	tsOld.data.Messages = []api.Message{mOld}
	aOld.tk.subRuns = map[string]*tkSubRun{
		"call-old": {polling: true, seen: time.Now()},
	}
	texts = renderBadge(aOld, &tsOld.data.Messages[0], &tsOld.data.Messages[0].Message.Parts[0])
	if !hasText(texts, "Completed") {
		t.Fatalf("old historical async task should not falsely spin: %v", texts)
	}
}

func TestArtOutputsTracksBackgroundAndAsyncSubagents(t *testing.T) {
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage("en") })

	mkPart := func(raw string) api.Part {
		var p api.Part
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}

	a, ts := liveApp()
	testDockAgentsCleanup(t, a)
	a.current = "t1"
	a.generating["t1"] = true

	m := api.Message{
		ID:        "t1--m1",
		ThreadID:  "t1",
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
		Message: api.UIMessage{
			ID:   "m1",
			Role: "assistant",
			Parts: []api.Part{
				mkPart(`{"type":"tool-Task","toolCallId":"bg-native","state":"output-available","input":{"description":"Native bg","subagent_type":"coder","prompt":"work"},"output":{"taskId":"task-bg-1","status":"running","message":"Agent started in background."}}`),
				mkPart(`{"type":"tool-Task","toolCallId":"bg-acp","state":"output-available","asyncAgentLaunched":true,"input":{"description":"ACP async","subagent_type":"Explore","prompt":"search"},"output":[{"type":"text","text":"Async agent launched successfully."}]}`),
				mkPart(`{"type":"tool-Task","toolCallId":"fg-done","state":"output-available","input":{"description":"Done fg","subagent_type":"Explore","prompt":"done"},"output":{"status":"completed","result":"ok"}}`),
			},
		},
	}
	ts.data.Messages = []api.Message{m}
	s := a.artSFor(false)

	_, tasks := a.artOutputs(s, "t1", ts.data.Messages)
	byID := func(list []outTask) map[string]outTask {
		out := map[string]outTask{}
		for _, tk := range list {
			out[tk.id] = tk
		}
		return out
	}
	got := byID(tasks)
	if !got["bg-native"].running {
		t.Fatalf("native background Task should be running in Subagents dock, got %+v", got["bg-native"])
	}
	if !got["bg-acp"].running {
		t.Fatalf("ACP async Task should be running while streaming, got %+v", got["bg-acp"])
	}
	if got["fg-done"].running {
		t.Fatalf("completed foreground Task should not be running, got %+v", got["fg-done"])
	}

	// When native background task resolves to completed in tk.live, cache invalidates and flips to done.
	a.tk.live["task-bg-1"].task = &api.TkTask{ID: "task-bg-1", Status: "completed"}
	// When parent stops streaming and ACP subagent run is still unfinished (even with 0 parts), ACP stays running.
	a.generating["t1"] = false
	a.tk.subRuns = map[string]*tkSubRun{
		"bg-acp": {run: &api.TkSubagentRun{Found: true, Finished: false}},
	}
	_, tasks = a.artOutputs(s, "t1", ts.data.Messages)
	got = byID(tasks)
	if got["bg-native"].running || got["bg-native"].failed {
		t.Fatalf("completed native bg task should flip to done, got %+v", got["bg-native"])
	}
	if !got["bg-acp"].running {
		t.Fatalf("unfinished ACP subagent should stay running in dock after turn ends, got %+v", got["bg-acp"])
	}

	// When native task fails and ACP subagent finishes, dock updates accordingly.
	a.tk.live["task-bg-1"].task = &api.TkTask{ID: "task-bg-1", Status: "failed"}
	a.tk.subRuns["bg-acp"].run = &api.TkSubagentRun{Found: true, Finished: true}
	_, tasks = a.artOutputs(s, "t1", ts.data.Messages)
	got = byID(tasks)
	if got["bg-native"].running || !got["bg-native"].failed {
		t.Fatalf("failed native bg task should mark failed, got %+v", got["bg-native"])
	}
	if got["bg-acp"].running {
		t.Fatalf("finished ACP subagent should flip to done, got %+v", got["bg-acp"])
	}
}
