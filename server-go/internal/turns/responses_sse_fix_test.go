package turns

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/copilot"
	"github.com/yetone/alma/server-go/ai/openai"
	"github.com/yetone/alma/server-go/ai/provider"
)

// chunkedReader delivers data in small fixed-size reads to exercise multi-byte
// UTF-8 and CRLF boundaries inside sseFix.
type chunkedReader struct {
	data []byte
	step int
}

func (c *chunkedReader) Read(p []byte) (int, error) {
	if len(c.data) == 0 {
		return 0, io.EOF
	}
	n := c.step
	if n <= 0 || n > len(p) {
		n = len(p)
	}
	if n > len(c.data) {
		n = len(c.data)
	}
	copy(p, c.data[:n])
	c.data = c.data[n:]
	return n, nil
}

func responsesModelWithSSE(body io.Reader, contentType string) provider.LanguageModel {
	key := "test-key"
	return openai.New(openai.Settings{
		APIKey:  &key,
		BaseURL: "https://api.example.test/v1",
		Fetch:   withSSE(sseAnswer(body, contentType), nil, nil),
	}).Responses("deepseek-v4.1-flash-1214")
}

// sseAnswer answers every request with body.
func sseAnswer(body io.Reader, contentType string) func(*http.Request) (*http.Response, error) {
	return func(r *http.Request) (*http.Response, error) {
		h := http.Header{}
		h.Set("Content-Type", contentType)
		return &http.Response{
			StatusCode: 200,
			Header:     h,
			Body:       io.NopCloser(body),
			Request:    r,
		}, nil
	}
}

func TestResponsesSSEMissingItemIDAndCreatedAt(t *testing.T) {
	events := []string{
		`{"type":"response.created","response":{"id":"resp_openkodo_1","model":"deepseek-v4.1-flash-1214","object":"response","output":[],"status":"in_progress","store":false}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1","encrypted_content":null}}`,
		`{"type":"response.reasoning_summary_text.delta","item_id":"rs_1","summary_index":0,"delta":"Compute 2+2 in English first."}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_1","encrypted_content":null}}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}}`,
		// Missing item_id + gateway hardcoding output_index: 0 while message is at output_index: 1
		`{"content_index":0,"delta":"2+2","output_index":0,"type":"response.output_text.delta"}`,
		// Empty item_id + omitted output_index
		`{"content_index":0,"delta":"等于4。","item_id":"","type":"response.output_text.delta"}`,
		`{"type":"response.output_text.done","output_index":1,"content_index":0,"text":"2+2等于4。"}`,
		`{"type":"response.output_item.done","output_index":1,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"2+2等于4。","annotations":[]}]}}`,
		`{"type":"response.completed","response":{"id":"resp_openkodo_1","incomplete_details":null,"output":[{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"2+2等于4。","annotations":[]}]}],"usage":{"input_tokens":12,"output_tokens":30,"output_tokens_details":{"reasoning_tokens":18}}}}`,
	}
	var raw bytes.Buffer
	for _, ev := range events {
		raw.WriteString("data: ")
		raw.WriteString(ev)
		raw.WriteString("\r\n\r\n")
	}

	m := responsesModelWithSSE(&chunkedReader{data: raw.Bytes(), step: 17}, "text/event-stream; charset=utf-8")
	res := ai.StreamText(context.Background(), ai.StreamTextOptions{
		Model:         m,
		PromptOptions: ai.PromptOptions{Prompt: strPtr("2+2=?")},
	})

	var text, reasoning strings.Builder
	var respID string
	var finish string
	for p := range res.FullStream() {
		switch p.Type {
		case "text-delta":
			text.WriteString(p.Text)
		case "reasoning-delta":
			reasoning.WriteString(p.Text)
		case "finish-step":
			if p.Response != nil {
				respID = p.Response.ID
			}
			finish = p.FinishReason
		case "error":
			t.Fatalf("unexpected stream error: %v", p.Error)
		}
	}

	if got := text.String(); got != "2+2等于4。" {
		t.Fatalf("text = %q, want %q", got, "2+2等于4。")
	}
	if got := reasoning.String(); got != "Compute 2+2 in English first." {
		t.Fatalf("reasoning = %q, want %q", got, "Compute 2+2 in English first.")
	}
	if finish != "stop" {
		t.Fatalf("finishReason = %q, want stop", finish)
	}
	if respID != "resp_openkodo_1" {
		t.Fatalf("response.id = %q, want resp_openkodo_1", respID)
	}
}

func TestResponsesSSEToolAndReasoningMissingItemID(t *testing.T) {
	events := []string{
		`{"type":"response.created","response":{"id":"resp_fc"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_9"}}`,
		// Omitted item_id AND omitted summary_index
		`{"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"Calling weather tool."}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_9"}}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc_9","call_id":"call_9","name":"get_weather","arguments":""}}`,
		// Hardcoded output_index: 0 after reasoning at 0, plus omitted output_index on second delta and done
		`{"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"city\":"}`,
		`{"type":"response.function_call_arguments.delta","delta":"\"Shanghai\"}"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","call_id":"call_9","name":"get_weather","arguments":"{\"city\":\"Shanghai\"}","status":"completed"}}`,
		`{"type":"response.completed","response":{"incomplete_details":null,"usage":{"input_tokens":8,"output_tokens":16}}}`,
	}
	var sse strings.Builder
	for _, ev := range events {
		sse.WriteString("data:" + ev + "\n\n")
	}

	m := responsesModelWithSSE(strings.NewReader(sse.String()), "text/event-stream")
	res, err := m.DoStream(context.Background(), provider.CallOptions{
		Prompt: provider.Prompt{{Role: provider.RoleUser, Content: []provider.Part{{Type: provider.PartText, Text: "Weather?"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}

	var reasoning, toolArgs strings.Builder
	var metaID, gotCallID, gotToolName, gotToolInput string
	for p := range res.Stream {
		switch p.Type {
		case provider.StreamResponseMetadata:
			metaID = p.ID
		case provider.StreamReasoningDelta:
			reasoning.WriteString(p.Delta)
		case provider.StreamToolInputDelta:
			toolArgs.WriteString(p.Delta)
		case provider.StreamToolCall:
			gotCallID, gotToolName, gotToolInput = p.ToolCallID, p.ToolName, p.Input
		case provider.StreamError:
			t.Fatalf("unexpected error part: %v", p.Error)
		}
	}

	if metaID != "resp_fc" {
		t.Fatalf("response metadata id = %q, want resp_fc", metaID)
	}
	if reasoning.String() != "Calling weather tool." {
		t.Fatalf("reasoning = %q", reasoning.String())
	}
	if toolArgs.String() != `{"city":"Shanghai"}` {
		t.Fatalf("toolArgs = %q", toolArgs.String())
	}
	if gotCallID != "call_9" || gotToolName != "get_weather" || gotToolInput != `{"city":"Shanghai"}` {
		t.Fatalf("toolCall = (%q, %q, %q)", gotCallID, gotToolName, gotToolInput)
	}
}

func TestResponsesSSEClosedExplicitIDDoesNotHijackOpenParallelTool(t *testing.T) {
	events := []string{
		`{"type":"response.created","response":{"id":"resp_par"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"tool_a","arguments":""}}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc_2","call_id":"call_2","name":"tool_b","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":0,"delta":"{\"a\":1}"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"tool_a","arguments":"{\"a\":1}","status":"completed"}}`,
		// Late function_call_arguments.done and duplicate output_item.done for closed fc_1 must not hijack open fc_2 at output_index: 1
		`{"type":"response.function_call_arguments.done","item_id":"fc_1","output_index":0,"arguments":"{\"a\":1}"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"tool_a","arguments":"{\"a\":1}","status":"completed"}}`,
		`{"type":"response.function_call_arguments.delta","delta":"{\"b\":2}"}`,
		`{"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","id":"fc_2","call_id":"call_2","name":"tool_b","arguments":"{\"b\":2}","status":"completed"}}`,
		`{"type":"response.completed","response":{"incomplete_details":null,"usage":{"input_tokens":8,"output_tokens":16}}}`,
	}
	var sse strings.Builder
	for _, ev := range events {
		sse.WriteString("data:" + ev + "\n\n")
	}
	m := responsesModelWithSSE(strings.NewReader(sse.String()), "text/event-stream")
	res, err := m.DoStream(context.Background(), provider.CallOptions{
		Prompt: provider.Prompt{{Role: provider.RoleUser, Content: []provider.Part{{Type: provider.PartText, Text: "Run both"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var deltas []string
	var sawCall2 bool
	for p := range res.Stream {
		switch p.Type {
		case provider.StreamToolInputDelta:
			deltas = append(deltas, p.Delta)
		case provider.StreamToolCall:
			if p.ToolCallID == "call_2" && p.ToolName == "tool_b" && p.Input == `{"b":2}` {
				sawCall2 = true
			}
		case provider.StreamError:
			t.Fatalf("unexpected error part: %v", p.Error)
		}
	}
	if strings.Join(deltas, "|") != `{"a":1}|{"b":2}` {
		t.Fatalf("deltas = %v", deltas)
	}
	if !sawCall2 {
		t.Fatalf("missing intact call_2 tool call")
	}
}

func TestResponsesSSEFallbacksAndNoDuplicateOnSpecCompliant(t *testing.T) {
	read := func(t *testing.T, m provider.LanguageModel) string {
		t.Helper()
		res := ai.StreamText(context.Background(), ai.StreamTextOptions{Model: m, PromptOptions: ai.PromptOptions{Prompt: strPtr("hi")}})
		var text strings.Builder
		for p := range res.FullStream() {
			if p.Type == "error" {
				t.Fatalf("unexpected stream error: %v", p.Error)
			}
			if p.Type == "text-delta" {
				text.WriteString(p.Text)
			}
		}
		return text.String()
	}
	stream := func(events []string) io.Reader {
		var sse strings.Builder
		for _, ev := range events {
			sse.WriteString("data: " + ev + "\n\n")
		}
		return strings.NewReader(sse.String())
	}
	run := func(t *testing.T, events []string) string {
		t.Helper()
		return read(t, responsesModelWithSSE(stream(events), "text/event-stream"))
	}

	const usage = `{"input_tokens":5,"output_tokens":5}`

	t.Run("output_text.done fallback", func(t *testing.T) {
		got := run(t, []string{
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_done_only"}}`,
			`{"type":"response.output_text.done","output_index":0,"content_index":0,"text":"from text.done"}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_done_only","content":[{"type":"output_text","text":"from text.done"}]}}`,
			`{"type":"response.completed","response":{"incomplete_details":null,"usage":` + usage + `}}`,
		})
		if got != "from text.done" {
			t.Fatalf("got %q, want %q", got, "from text.done")
		}
	})

	t.Run("output_item.done fallback", func(t *testing.T) {
		got := run(t, []string{
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_item_done"}}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_item_done","content":[{"type":"output_text","text":"from item.done"}]}}`,
			`{"type":"response.completed","response":{"incomplete_details":null,"usage":` + usage + `}}`,
		})
		if got != "from item.done" {
			t.Fatalf("got %q, want %q", got, "from item.done")
		}
	})

	t.Run("response.completed fallback", func(t *testing.T) {
		got := run(t, []string{
			`{"type":"response.completed","response":{"incomplete_details":null,"output":[{"type":"message","id":"msg_completed","role":"assistant","content":[{"type":"output_text","text":"from completed"}]}],"usage":` + usage + `}}`,
		})
		if got != "from completed" {
			t.Fatalf("got %q, want %q", got, "from completed")
		}
	})

	t.Run("output_item.done without content recovered from response.completed with event headers", func(t *testing.T) {
		raw := strings.Join([]string{
			`event: response.output_item.added` + "\n" + `data: {"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_no_content_done"}}` + "\n\n",
			`event: response.output_item.done` + "\n" + `data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_no_content_done"}}` + "\n\n",
			`event: response.completed` + "\n" + `data: {"type":"response.completed","response":{"incomplete_details":null,"output":[{"type":"message","id":"msg_no_content_done","role":"assistant","content":[{"type":"output_text","text":"from completed after bare done"}]}],"usage":` + usage + `}}` + "\n\n",
		}, "")
		// Verify wire event: headers match each frame's JSON type
		var wireBuf bytes.Buffer
		base := func(r *http.Request) (*http.Response, error) {
			h := http.Header{}
			h.Set("Content-Type", "text/event-stream")
			return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(raw)), Request: r}, nil
		}
		resp, err := withSSE(base, nil, nil)(&http.Request{})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(&wireBuf, resp.Body)
		_ = resp.Body.Close()
		for _, block := range strings.Split(strings.TrimSpace(wireBuf.String()), "\n\n") {
			lines := strings.Split(strings.TrimSpace(block), "\n")
			if len(lines) != 2 || !strings.HasPrefix(lines[0], "event: ") || !strings.HasPrefix(lines[1], "data: ") {
				t.Fatalf("unexpected SSE block framing: %q", block)
			}
			evName := strings.TrimPrefix(lines[0], "event: ")
			if !strings.Contains(lines[1], `"type":"`+evName+`"`) {
				t.Fatalf("mismatched event header %q for data %q", evName, lines[1])
			}
		}

		m := responsesModelWithSSE(strings.NewReader(raw), "text/event-stream")
		res := ai.StreamText(context.Background(), ai.StreamTextOptions{Model: m, PromptOptions: ai.PromptOptions{Prompt: strPtr("hi")}})
		var text strings.Builder
		for p := range res.FullStream() {
			if p.Type == "error" {
				t.Fatalf("unexpected stream error: %v", p.Error)
			}
			if p.Type == "text-delta" {
				text.WriteString(p.Text)
			}
		}
		if got := text.String(); got != "from completed after bare done" {
			t.Fatalf("got %q, want %q", got, "from completed after bare done")
		}
	})

	t.Run("multi-message recovery and duplicate added or unindexed delta safety", func(t *testing.T) {
		got := run(t, []string{
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_c","phase":"commentary"}}`,
			`{"type":"response.output_text.delta","output_index":0,"delta":"step1 "}`,
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_c","phase":"commentary"}}`,
			`{"type":"response.output_text.done","output_index":0,"content_index":1,"text":"step1 "}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_c","phase":"commentary","content":[{"type":"output_text","text":"step1 "}]}}`,
			`{"type":"response.completed","response":{"incomplete_details":null,"output":[{"type":"message","id":"msg_c","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"step1 "}]},{"type":"message","id":"msg_f","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"final2"}]}],"usage":` + usage + `}}`,
		})
		if got != "step1 final2" {
			t.Fatalf("got %q, want %q", got, "step1 final2")
		}
	})

	t.Run("closed commentary plus open final_answer without deltas does not cross-alias", func(t *testing.T) {
		got := run(t, []string{
			`{"type":"response.output_item.added","output_index":1,"item":{"type":"message","id":"msg_c2","phase":"commentary"}}`,
			`{"type":"response.output_text.delta","item_id":"msg_c2","output_index":1,"content_index":0,"delta":"Checking files... "}`,
			`{"type":"response.output_item.done","output_index":1,"item":{"type":"message","id":"msg_c2","phase":"commentary","content":[{"type":"output_text","text":"Checking files... "}]}}`,
			`{"type":"response.output_item.added","output_index":2,"item":{"type":"message","id":"msg_f2","phase":"final_answer"}}`,
			`{"type":"response.completed","response":{"incomplete_details":null,"output":[{"type":"message","id":"msg_c2","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"Checking files... "}]},{"type":"message","id":"msg_f2","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"Done: 42."}]}],"usage":` + usage + `}}`,
		})
		if got != "Checking files... Done: 42." {
			t.Fatalf("got %q, want %q", got, "Checking files... Done: 42.")
		}
	})

	t.Run("spec-compliant stream and orphan pre-item delta", func(t *testing.T) {
		got := run(t, []string{
			`{"type":"response.output_text.delta","delta":"orphan before item added"}`,
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_spec"}}`,
			`{"type":"response.output_text.delta","item_id":"msg_spec","output_index":0,"content_index":0,"delta":"spec "}`,
			`{"type":"response.output_text.delta","item_id":"msg_spec","output_index":0,"content_index":0,"delta":"ok"}`,
			`{"type":"response.output_text.done","item_id":"msg_spec","output_index":0,"content_index":0,"text":"spec ok"}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_spec","content":[{"type":"output_text","text":"spec ok"}]}}`,
			`{"type":"response.completed","response":{"incomplete_details":null,"output":[{"type":"message","id":"msg_spec","role":"assistant","content":[{"type":"output_text","text":"spec ok"}]}],"usage":` + usage + `}}`,
		})
		if got != "spec ok" {
			t.Fatalf("got %q, want %q", got, "spec ok")
		}
	})

	t.Run("another id on every event", func(t *testing.T) {
		// GitHub Copilot does this, and a reader of its own takes it.
		events := stream([]string{
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"A"}}`,
			`{"type":"response.output_text.delta","item_id":"B","output_index":0,"content_index":0,"delta":"once "}`,
			`{"type":"response.output_text.delta","item_id":"C","output_index":0,"content_index":0,"delta":"only"}`,
			`{"type":"response.output_text.done","item_id":"D","output_index":0,"content_index":0,"text":"once only"}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"E","content":[{"type":"output_text","text":"once only"}]}}`,
			`{"type":"response.completed","response":{"incomplete_details":null,"output":[{"type":"message","id":"F","role":"assistant","content":[{"type":"output_text","text":"once only"}]}],"usage":` + usage + `}}`,
		})
		got := read(t, copilot.New(copilot.Settings{
			BaseURL: "https://api.example.test",
			Fetch:   withSSE(sseAnswer(events, "text/event-stream"), nil, nil),
		}).Responses("gpt-5"))
		if got != "once only" {
			t.Fatalf("got %q, want %q", got, "once only")
		}
	})
}
