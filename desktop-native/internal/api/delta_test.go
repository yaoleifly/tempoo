package api

import (
	"encoding/json"
	"strings"
	"testing"
)

func asst(id string, parts ...Part) Message {
	return Message{ID: id, ThreadID: "t", Message: UIMessage{ID: id, Role: "assistant", Parts: parts}}
}

func TestAccumulatorSeqOrderingAndGaps(t *testing.T) {
	a := NewAccumulator(asst("m", Part{Type: "text"}))
	a.Apply([]Delta{{Type: "text_append", Seq: 1, PartIndex: 0, Text: "a"}})
	// seq 3 arrives before 2: held as pending.
	a.Apply([]Delta{{Type: "text_append", Seq: 3, PartIndex: 0, Text: "c"}})
	if got := a.Msg.Message.Parts[0].Text; got != "a" {
		t.Fatalf("gap applied early: %q", got)
	}
	a.Apply([]Delta{{Type: "text_append", Seq: 2, PartIndex: 0, Text: "b"}})
	if got := a.Msg.Message.Parts[0].Text; got != "abc" {
		t.Fatalf("pending not drained: %q", got)
	}
	// duplicates are skipped
	if a.Apply([]Delta{{Type: "text_append", Seq: 2, PartIndex: 0, Text: "b"}}) {
		t.Fatal("duplicate reported a change")
	}
	if a.LastSeq != 3 {
		t.Fatalf("lastSeq %d", a.LastSeq)
	}
	// out-of-order inside one batch is sorted
	a.Apply([]Delta{{Type: "text_append", Seq: 5, PartIndex: 0, Text: "e"}, {Type: "text_append", Seq: 4, PartIndex: 0, Text: "d"}})
	if got := a.Msg.Message.Parts[0].Text; got != "abcde" {
		t.Fatalf("batch order: %q", got)
	}
}

func TestAccumulatorToolLifecycle(t *testing.T) {
	a := NewAccumulator(asst("m"))
	var p Part
	_ = json.Unmarshal([]byte(`{"type":"tool-bash","toolCallId":"c1","state":"input-streaming","input":{}}`), &p)
	// output streams in before the part exists: buffered.
	a.Apply([]Delta{{Type: "tool_output_streaming", PartIndex: -1, ToolCallID: "c1", Stream: &StreamOutput{Stdout: "early "}}})
	a.Apply([]Delta{{Type: "part_add", Seq: 1, Part: &p}})
	a.Apply([]Delta{{Type: "tool_input_append", Seq: 2, PartIndex: 0, InputKey: "command", Text: "ls "}})
	a.Apply([]Delta{{Type: "tool_input_append", Seq: 3, PartIndex: 0, InputKey: "command", Text: "-la"}})
	a.Apply([]Delta{{Type: "tool_output_streaming", PartIndex: -1, ToolCallID: "c1", Stream: &StreamOutput{Stdout: "late"}}})
	a.Apply([]Delta{{Type: "tool_output_set", Seq: 4, PartIndex: 0, State: "output-available", Output: json.RawMessage(`"ok"`)}})
	got := a.Msg.Message.Parts[0]
	var in map[string]string
	_ = json.Unmarshal(got.Input, &in)
	if in["command"] != "ls -la" {
		t.Fatalf("input %v", in)
	}
	if got.Stream == nil || got.Stream.Stdout != "early late" {
		t.Fatalf("stream %+v", got.Stream)
	}
	if got.State != "output-available" || string(got.Output) != `"ok"` {
		t.Fatalf("output %s %s", got.State, got.Output)
	}
	// part_update by toolCallId
	a.Apply([]Delta{{Type: "part_update", Seq: 5, PartIndex: -1, ToolCallID: "c1", Updates: map[string]json.RawMessage{"state": json.RawMessage(`"output-error"`)}}})
	if a.Msg.Message.Parts[0].State != "output-error" {
		t.Fatal("part_update by toolCallId")
	}
	// the stream keeps through a JSON round trip
	b, _ := json.Marshal(a.Msg.Message.Parts[0])
	if !strings.Contains(string(b), `"streamingOutput"`) {
		t.Fatalf("lost streamingOutput: %s", b)
	}
}

func TestStreamTailCap(t *testing.T) {
	s := appendTail(strings.Repeat("x", MaxStreamTail), "yz")
	if len([]rune(s)) != MaxStreamTail || !strings.HasSuffix(s, "yz") {
		t.Fatalf("tail len %d", len([]rune(s)))
	}
}

func TestMergeSnapshotKeepsLiveAhead(t *testing.T) {
	a := NewAccumulator(asst("m", Part{Type: "text"}))
	a.Apply([]Delta{{Type: "text_append", Seq: 1, PartIndex: 0, Text: "hello world"}})
	// a stale server copy (shorter text) must not roll the stream back
	a.MergeSnapshot(asst("m", Part{Type: "text", Text: "hello"}))
	if a.Msg.Message.Parts[0].Text != "hello world" {
		t.Fatalf("rolled back: %q", a.Msg.Message.Parts[0].Text)
	}
	// a longer authoritative copy replaces
	a.MergeSnapshot(asst("m", Part{Type: "text", Text: "hello world!!"}, Part{Type: "text", Text: "x"}))
	if len(a.Msg.Message.Parts) != 2 || a.Msg.Message.Parts[0].Text != "hello world!!" {
		t.Fatalf("not replaced: %+v", a.Msg.Message.Parts)
	}
	if a.LastSeq != 1 {
		t.Fatal("lastSeq must survive a snapshot")
	}
}

func TestMetadataUpdate(t *testing.T) {
	a := NewAccumulator(asst("m"))
	d := 2
	a.Msg.Metadata.Depth = &d
	a.Apply([]Delta{{Type: "metadata_update", Seq: 1, Metadata: map[string]json.RawMessage{"usage": json.RawMessage(`{"in":1}`)}}})
	if a.Msg.Metadata.Depth == nil || *a.Msg.Metadata.Depth != 2 {
		t.Fatal("metadata_update lost typed fields")
	}
	if _, ok := a.Msg.Metadata.Extra["usage"]; !ok {
		t.Fatal("metadata_update did not merge")
	}
}

// Discord (tangcuyu): a message_updated carrying the database copy, written a
// beat behind the stream, put finished Read rows back on "Reading".
func TestMergeSnapshotNeverRunsAFinishedToolAgain(t *testing.T) {
	part := func(state string) Part {
		var p Part
		if err := json.Unmarshal([]byte(`{"type":"tool-Read","toolCallId":"c1","state":"`+state+`","input":{"file_path":"a.rs"}}`), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	a := NewAccumulator(asst("m", Part{Type: "text"}, part("input-available")))
	a.Apply([]Delta{{Type: "text_append", Seq: 1, PartIndex: 0, Text: "hi"}})
	a.Apply([]Delta{{Type: "tool_output_set", Seq: 2, PartIndex: 1, State: "output-available", Output: json.RawMessage(`"ok"`)}})
	a.MergeSnapshot(asst("m", Part{Type: "text", Text: "hi"}, part("input-available")))
	if got := a.Msg.Message.Parts[1].State; got != "output-available" {
		t.Fatalf("ahead merge regressed: %q", got)
	}
	a.MergeSnapshot(asst("m", Part{Type: "text", Text: "hi there"}, part("input-available")))
	if got := a.Msg.Message.Parts[1]; got.State != "output-available" || string(got.Output) != `"ok"` {
		t.Fatalf("replace regressed: %q %s", got.State, got.Output)
	}
	a.MergeSnapshot(asst("m", Part{Type: "text", Text: "hi there"}, part("output-error")))
	if got := a.Msg.Message.Parts[1].State; got != "output-error" {
		t.Fatalf("a terminal snapshot state is taken: %q", got)
	}
}

// Discord (xiaoyumuxi): resuming a stopped/interrupted Task transitions the
// parent tool-Task part from output-error ("Generation stopped") back to
// input-available with a brand-new taskId and running status, clearing errorText.
func TestMergeSnapshotAllowsResumedTaskTransition(t *testing.T) {
	mkTask := func(raw string) Part {
		var p Part
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Ahead path (mergeMetadataAndTools): output-error with no output -> resumed input-available.
	a := NewAccumulator(asst("m",
		Part{Type: "text", Text: "delegating"},
		mkTask(`{"type":"tool-Task","toolCallId":"c1","state":"output-error","errorText":"Generation stopped","input":{"description":"work"}}`),
	))
	a.Apply([]Delta{{Type: "text_append", Seq: 1, PartIndex: 0, Text: " more"}})
	resumedPart := mkTask(`{"type":"tool-Task","toolCallId":"c1","state":"input-available","input":{"description":"work"},"output":{"taskId":"task-new","status":"running","message":"Agent resumed from interruption point."}}`)
	a.MergeSnapshot(asst("m", Part{Type: "text", Text: "delegating more"}, resumedPart))
	got := a.Msg.Message.Parts[1]
	if got.State != "input-available" || got.ErrorText != "" {
		t.Fatalf("ahead resumed transition blocked: state=%q errorText=%q", got.State, got.ErrorText)
	}
	if id, st, _ := taskOutputMeta(got.Output); id != "task-new" || st != "running" {
		t.Fatalf("ahead resumed output mismatch: id=%q status=%q", id, st)
	}

	// Replace path (preserveLiveToolParts): output-error with old taskId -> resumed input-available with new taskId.
	b := NewAccumulator(asst("m",
		Part{Type: "text", Text: "a"},
		mkTask(`{"type":"tool-Task","toolCallId":"c1","state":"output-error","errorText":"Interrupted (app restarted)","input":{"description":"work"},"output":{"taskId":"task-old","status":"failed","updatedAt":"2026-12-15T00:00:00Z"}}`),
	))
	b.MergeSnapshot(asst("m",
		Part{Type: "text", Text: "a longer"},
		mkTask(`{"type":"tool-Task","toolCallId":"c1","state":"input-available","input":{"description":"work"},"output":{"taskId":"task-new-2","status":"running","updatedAt":"2026-12-15T00:05:00Z"}}`),
	))
	gotB := b.Msg.Message.Parts[1]
	if gotB.State != "input-available" || gotB.ErrorText != "" {
		t.Fatalf("replace resumed transition blocked: state=%q errorText=%q", gotB.State, gotB.ErrorText)
	}

	// Stale snapshot for the SAME taskId must NOT regress a finished task back to running.
	c := NewAccumulator(asst("m",
		Part{Type: "text", Text: "done"},
		mkTask(`{"type":"tool-Task","toolCallId":"c1","state":"output-available","input":{"description":"work"},"output":{"taskId":"task-new-2","status":"completed","result":"ok","updatedAt":"2026-12-15T00:10:00Z"}}`),
	))
	c.MergeSnapshot(asst("m",
		Part{Type: "text", Text: "done!"},
		mkTask(`{"type":"tool-Task","toolCallId":"c1","state":"input-available","input":{"description":"work"},"output":{"taskId":"task-new-2","status":"running","updatedAt":"2026-12-15T00:05:00Z"}}`),
	))
	if gotC := c.Msg.Message.Parts[1]; gotC.State != "output-available" {
		t.Fatalf("same-taskId snapshot regressed finished task: %q", gotC.State)
	}
	// Stale snapshot from an OLDER taskId must NOT overwrite a newer completed run.
	c.MergeSnapshot(asst("m",
		Part{Type: "text", Text: "done!!"},
		mkTask(`{"type":"tool-Task","toolCallId":"c1","state":"input-available","input":{"description":"work"},"output":{"taskId":"task-old","status":"running","updatedAt":"2026-12-15T00:01:00Z"}}`),
	))
	if gotC := c.Msg.Message.Parts[1]; gotC.State != "output-available" {
		t.Fatalf("older taskId snapshot regressed finished task: %q", gotC.State)
	}
}

func TestMergeSnapshotPreservesAndBackfillsACPFlags(t *testing.T) {
	mkPart := func(raw string) Part {
		var p Part
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	hasRaw := func(p Part, key string) bool {
		_, ok := partExtraRaw(&p, key)
		return ok
	}

	// preserveLiveToolParts: live part already has asyncAgentLaunched + parentToolCallId;
	// a snapshot replacing the message without those fields must keep them.
	a := NewAccumulator(asst("m",
		Part{Type: "text", Text: "a"},
		mkPart(`{"type":"tool-Task","toolCallId":"c1","state":"output-available","asyncAgentLaunched":true,"parentToolCallId":"p0"}`),
	))
	a.MergeSnapshot(asst("m",
		Part{Type: "text", Text: "a longer"},
		mkPart(`{"type":"tool-Task","toolCallId":"c1","state":"output-available"}`),
	))
	got := a.Msg.Message.Parts[1]
	if !hasRaw(got, "asyncAgentLaunched") || !hasRaw(got, "parentToolCallId") {
		t.Fatalf("preserveLiveToolParts dropped ACP flags: raw=%s", got.Raw)
	}

	// mergeMetadataAndTools (ahead path): snapshot backfills asyncAgentLaunched + parentToolCallId.
	b := NewAccumulator(asst("m",
		Part{Type: "text", Text: "hello"},
		mkPart(`{"type":"tool-Task","toolCallId":"c1","state":"output-available"}`),
	))
	b.Apply([]Delta{{Type: "text_append", Seq: 1, PartIndex: 0, Text: " world"}})
	b.MergeSnapshot(asst("m",
		Part{Type: "text", Text: "hello"},
		mkPart(`{"type":"tool-Task","toolCallId":"c1","state":"output-available","asyncAgentLaunched":true,"parentToolCallId":"p0"}`),
	))
	gotB := b.Msg.Message.Parts[1]
	if !hasRaw(gotB, "asyncAgentLaunched") || !hasRaw(gotB, "parentToolCallId") {
		t.Fatalf("mergeMetadataAndTools failed to backfill ACP flags: raw=%s", gotB.Raw)
	}
}

func TestAccumulatorDetectsDroppedSeq1OnEmptyMessage(t *testing.T) {
	a := NewAccumulator(asst("m"))
	// seq=1 (part_add) dropped; seq=2 (text_append) arrives first.
	a.Apply([]Delta{{Type: "text_append", Seq: 2, PartIndex: 0, Text: "world"}})
	if !a.HasGap() || a.LastSeq != 0 {
		t.Fatalf("expected gap buffered at LastSeq=0, got hasGap=%v lastSeq=%d", a.HasGap(), a.LastSeq)
	}
	// Late seq=1 arrives and drains seq=2.
	a.Apply([]Delta{{Type: "part_add", Seq: 1, PartIndex: 0, HasPartIndex: true, Part: &Part{Type: "text", Text: "hello ", State: "streaming"}}})
	if a.HasGap() || len(a.Msg.Message.Parts) != 1 || a.Msg.Message.Parts[0].Text != "hello world" {
		t.Fatalf("expected seq=1 to drain seq=2 into 'hello world', got hasGap=%v parts=%+v", a.HasGap(), a.Msg.Message.Parts)
	}
}

func TestMergeSnapshotNeverTruncatesStreamingToolInput(t *testing.T) {
	var p Part
	_ = json.Unmarshal([]byte(`{"type":"tool-Write","toolCallId":"c1","state":"input-streaming","input":{"file_path":"a.go","content":"he"}}`), &p)
	a := NewAccumulator(asst("m", p))
	a.Apply([]Delta{{Type: "tool_input_append", Seq: 1, PartIndex: 0, InputKey: "content", Text: "llo world, long streamed body"}})
	// Stale snapshot with shorter content must not truncate streaming tool input.
	var stale Part
	_ = json.Unmarshal([]byte(`{"type":"tool-Write","toolCallId":"c1","state":"input-streaming","input":{"file_path":"a.go","content":"hel"}}`), &stale)
	a.MergeSnapshot(asst("m", stale))
	var in map[string]string
	_ = json.Unmarshal(a.Msg.Message.Parts[0].Input, &in)
	if in["content"] != "hello world, long streamed body" {
		t.Fatalf("stale snapshot truncated streaming tool input: %q", in["content"])
	}
}

func TestAccumulatorHandlesDynamicToolDeltas(t *testing.T) {
	a := NewAccumulator(asst("m"))
	var p Part
	_ = json.Unmarshal([]byte(`{"type":"dynamic-tool","toolName":"mcp_x","toolCallId":"c1","state":"input-streaming","input":{}}`), &p)
	a.Apply([]Delta{
		{Type: "part_add", Seq: 1, PartIndex: 0, HasPartIndex: true, Part: &p},
		{Type: "tool_input_append", Seq: 2, PartIndex: 0, InputKey: "q", Text: "alma"},
		{Type: "tool_output_set", Seq: 3, PartIndex: 0, State: "output-available", Output: json.RawMessage(`{"ok":true}`)},
	})
	got := a.Msg.Message.Parts[0]
	var in map[string]string
	_ = json.Unmarshal(got.Input, &in)
	if in["q"] != "alma" || got.State != "output-available" || string(got.Output) != `{"ok":true}` {
		t.Fatalf("dynamic-tool deltas not applied: in=%v state=%q out=%s", in, got.State, got.Output)
	}
}
