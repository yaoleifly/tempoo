//go:build contract

package contract

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// go-bridge(compaction) C4: a Go turn applies its mid-turn compaction itself
// (the kept tail, the archive, the summary or its fallback, the context_*
// broadcasts, the state), and Node keeps persistCompactionResult. One turn
// compacts twice (the first persisted, the second live-only and persisted at
// turn end); a second thread's summary call fails and the deterministic
// fallback applies. The broadcasts, the persisted compaction rows, the next
// step's request and the archives are the same in node and go modes
// (contract/testdata/c4-apply.golden.txt, recorded in node mode).

// c4Archive is an archive path (it names the sandbox and the archive's
// time); c4Context the date, mood and sent-at context before a user
// message; c4Objective the continuation's objective (that context, cut at
// a length the context's own length moves); c4Saved the token counts in
// the indicator (they move with the context's length too); c4ToolRun a
// Bash result's duration and working directory.
var (
	c4Archive   = regexp.MustCompile("/[^`\\s]*compaction-archive/[^`\\s]*\\.md")
	c4Context   = regexp.MustCompile(`(?s)\[Context: .*?\n\n\[Message sent-at[^\n]*\]`)
	c4Objective = regexp.MustCompile(`(?s)(Latest user objective to keep working on:\n).*?(\n</system-reminder>)`)
	c4Saved     = regexp.MustCompile(`Tokens: [\d,]+ → [\d,]+ \(saved ~-?[\d,]+\)`)
	c4ToolRun   = regexp.MustCompile(`"durationMs":\d+|"cwd":"[^"]*"`)
)

func c4Norm(s string) string {
	s = c4Context.ReplaceAllString(s, "[Context: <context>]")
	s = c4Objective.ReplaceAllString(s, "${1}<objective>${2}")
	s = c4Saved.ReplaceAllString(s, "Tokens: <counts>")
	s = c4Archive.ReplaceAllString(s, "<archive>")
	s = c4ToolRun.ReplaceAllStringFunc(s, func(m string) string { return m[:strings.Index(m, ":")] + ":<run>" })
	return c3Stamp.ReplaceAllString(s, "<time>")
}

// c4NormAll is v with c4Norm applied to every string in it.
func c4NormAll(v any) any {
	switch x := v.(type) {
	case string:
		return c4Norm(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = c4NormAll(e)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = c4NormAll(e)
		}
		return out
	}
	return v
}

// c4Rec labels row ids by first sight and records lines.
type c4Rec struct {
	t      *testing.T
	labels map[string]string
	lines  []string
}

func (r *c4Rec) label(id string) string {
	if l, ok := r.labels[id]; ok {
		return l
	}
	l := fmt.Sprintf("row%d", len(r.labels)+1)
	if strings.HasPrefix(id, "compaction-") || strings.Contains(id, "--compaction-") {
		l = "indicator" + l[3:]
	}
	r.labels[id] = l
	return l
}

func (r *c4Rec) line(format string, a ...any) { r.lines = append(r.lines, fmt.Sprintf(format, a...)) }

func c4JSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// tokens checks a context_* token count is a whole number and hides it:
// the kept messages carry the date and mood context, whose length moves
// with the clock (the golden would then differ between recordings).
func c4Tokens(t *testing.T, v any) float64 {
	t.Helper()
	n, ok := v.(float64)
	if !ok || n <= 0 || n != math.Trunc(n) {
		t.Fatalf("token count %v", v)
	}
	return n
}

func (r *c4Rec) events(evs []map[string]any, window float64) {
	t := r.t
	for i, ev := range evs {
		typ := str(ev["type"])
		data, _ := ev["data"].(map[string]any)
		switch typ {
		case "context_compaction_started":
			r.line("event %s %s", typ, c4JSON(map[string]any{"messageCount": data["messageCount"], "duringMultiTurn": data["duringMultiTurn"]}))
		case "context_compacted":
			c4Tokens(t, data["originalTokens"])
			c4Tokens(t, data["compactedTokens"])
			keys := make([]string, 0, len(data))
			for k := range data {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			r.line("event %s count=%v success=%v duringMultiTurn=%v keys=%v", typ, data["compactedMessageCount"], data["success"], data["duringMultiTurn"], keys)
		case "context_usage_update":
			// A compaction's update comes right after its context_compacted.
			// Any other is a turn's end gauge: Node sends it from an async
			// lookup after thread_generating false, a Go turn (lifecycle D3)
			// right after it, so whether it lands in this turn's events or
			// the next one's is timing, not behaviour.
			if data["contextWindow"] != window || i == 0 || str(evs[i-1]["type"]) != "context_compacted" {
				continue
			}
			total := c4Tokens(t, data["totalTokens"])
			if want := math.Round(total/window*100*10) / 10; data["usagePercent"] != want {
				t.Fatalf("usagePercent %v, want %v", data["usagePercent"], want)
			}
			r.line("event %s window=%v", typ, data["contextWindow"])
		case "message_updated":
			if dig(data, "metadata", "isCompacted") == true {
				r.line("event %s %s isCompacted", typ, r.label(str(data["id"])))
			}
		case "message_added":
			if dig(data, "metadata", "isCompactionIndicator") == true {
				r.line("event %s %s %s", typ, r.label(str(data["id"])), c4JSON(c4NormAll(dig(data, "message", "parts"))))
			}
		}
	}
}

// rows records each row's compaction metadata, in active-path order.
func (r *c4Rec) rows(c *ctClient, tid string, compacted map[float64]bool) {
	t := r.t
	msgs := c.get("/api/threads/" + esc(tid) + "/messages").Want(200).Arr()
	for _, m := range msgs {
		id := r.label(str(dig(m, "id")))
		meta, _ := dig(m, "metadata").(map[string]any)
		switch {
		case meta["isCompactionIndicator"] == true:
			var ids []string
			raw, _ := meta["compactedMessageIds"].([]any)
			for _, x := range raw {
				ids = append(ids, r.label(str(x)))
			}
			orig := c4Tokens(t, meta["originalTokens"])
			comp := c4Tokens(t, meta["compactedTokens"])
			if !compacted[comp] {
				t.Fatalf("indicator compactedTokens %v was not broadcast (%v)", comp, compacted)
			}
			// Not its parent and depth: Go gives an indicator written during a
			// turn both, Node leaves them empty.
			r.line("row %s indicator count=%v ids=%v orig>comp=%v summary=%q text=%s", id, meta["compactedMessageCount"], ids, orig > comp,
				c4Norm(str(meta["compactionSummary"])), c4JSON(c4NormAll(dig(m, "message", "parts"))))
		case meta["isCompacted"] == true:
			r.line("row %s %s compacted", id, str(dig(m, "message", "role")))
		default:
			r.line("row %s %s", id, str(dig(m, "message", "role")))
		}
	}
}

func TestC4MidTurnCompactionApply(t *testing.T) {
	c := newClient(t)
	home := ctSandboxHome(t, c)
	llm := ctLLM(t)
	model := b6Provider(t, c, "moonshot", llm.URL+"/v1", "mock-c4", nil)
	const window = 200000
	b6WindowModel(t, c, model, window)
	ws := wsDial(t, "/ws/threads")
	r := &c4Rec{t: t, labels: map[string]string{}}
	isSummary := func(q *mockllm.Request) bool {
		b := string(q.Body)
		return q.Stream && (strings.Contains(b, "You are writing a context checkpoint") || strings.Contains(b, "You are updating a context checkpoint"))
	}
	bash := func(id, echo string) mockllm.ToolCall {
		return mockllm.ToolCall{ID: id, Name: "Bash", Args: `{"command":"echo ` + echo + `","description":"contract test"}`}
	}
	seed := func(tid, tag string) {
		for i := 0; i < 5; i++ {
			text := fmt.Sprintf("ct-c4-%s-seed-%d hello", tag, i)
			llm.Once(func(q *mockllm.Request) bool { return q.Stream && strings.Contains(q.LastUserText(), text) },
				mockllm.Reply{Text: fmt.Sprintf("ct-c4-%s-reply-%d", tag, i)})
			evs := turnEvents(t, ws, generate(t, ws, tid, model, text), tid)
			if indexOf(evs, 0, isType("generation_completed")) < 0 {
				t.Fatalf("seed %s %d did not complete; types %v", tag, i, evTypes(evs))
			}
		}
	}
	compactedTokens := map[float64]bool{}
	note := func(evs []map[string]any) {
		for _, ev := range evs {
			if ev["type"] == "context_compacted" {
				compactedTokens[c4Tokens(t, dig(ev, "data", "compactedTokens"))] = true
			}
		}
	}
	request := func(name string, pred func(*mockllm.Request) bool) {
		for _, q := range llm.Requests() {
			q := q
			if isSummary(&q) || !pred(&q) {
				continue
			}
			var body map[string]any
			if err := json.Unmarshal(q.Body, &body); err != nil {
				t.Fatalf("%s body: %v", name, err)
			}
			// The system prompt is the turn's, not the compaction's.
			var msgs []any
			raw, _ := body["messages"].([]any)
			for _, m := range raw {
				if dig(m, "role") != "system" {
					msgs = append(msgs, c4NormAll(m))
				}
			}
			pretty, _ := json.MarshalIndent(msgs, "", "  ")
			r.line("request %s %s", name, pretty)
			return
		}
		t.Fatalf("no %s request", name)
	}

	// Thread A: compacts at step 1 (persisted) and step 3 (live-only).
	tidA := str(ctThread(t, c, map[string]any{"model": model})["id"])
	seed(tidA, "a")
	llm.Once(isSummary, mockllm.Reply{Text: "## ct-c4-summary-1"})
	llm.Once(isSummary, mockllm.Reply{Text: "## ct-c4-summary-2"})
	llm.On(func(q *mockllm.Request) bool { return q.Stream && q.HasToolResult("call_ct_c4_3") }, mockllm.Reply{Text: "ct-c4 done"})
	llm.On(func(q *mockllm.Request) bool { return q.Stream && q.HasToolResult("call_ct_c4_2") }, mockllm.Reply{
		ToolCalls: []mockllm.ToolCall{bash("call_ct_c4_3", "ct-c4-3")}, Usage: &mockllm.Usage{Input: 190000, Output: 20}})
	llm.On(func(q *mockllm.Request) bool { return q.Stream && q.HasToolResult("call_ct_c4_1") }, mockllm.Reply{
		ToolCalls: []mockllm.ToolCall{bash("call_ct_c4_2", "ct-c4-2")}, Usage: &mockllm.Usage{Input: 1500, Output: 20}})
	llm.Once(func(q *mockllm.Request) bool { return q.Stream && strings.Contains(q.LastUserText(), "ct-c4-a-go") }, mockllm.Reply{
		ToolCalls: []mockllm.ToolCall{bash("call_ct_c4_1", "ct-c4-1")}, Usage: &mockllm.Usage{Input: 190000, Output: 20}})
	evs := turnEvents(t, ws, generate(t, ws, tidA, model, "ct-c4-a-go"), tidA)
	if indexOf(evs, 0, isType("generation_completed")) < 0 {
		t.Fatalf("turn A did not complete; types %v", evTypes(evs))
	}
	note(evs)
	r.line("thread A")
	r.events(evs, window)
	r.rows(c, tidA, compactedTokens)
	request("A step 1", func(q *mockllm.Request) bool {
		return q.Stream && q.HasToolResult("call_ct_c4_1") && !q.HasToolResult("call_ct_c4_2")
	})
	request("A step 3", func(q *mockllm.Request) bool { return q.Stream && q.HasToolResult("call_ct_c4_3") })

	// Thread B: the summary call fails; the fallback summary applies.
	tidB := str(ctThread(t, c, map[string]any{"model": model})["id"])
	seed(tidB, "b")
	llm.On(isSummary, mockllm.Reply{Status: 400, ErrorMessage: "ct-c4 summary refused"})
	llm.On(func(q *mockllm.Request) bool { return q.Stream && q.HasToolResult("call_ct_c4_b") }, mockllm.Reply{Text: "ct-c4-b done"})
	llm.Once(func(q *mockllm.Request) bool { return q.Stream && strings.Contains(q.LastUserText(), "ct-c4-b-go") }, mockllm.Reply{
		ToolCalls: []mockllm.ToolCall{bash("call_ct_c4_b", "ct-c4-b")}, Usage: &mockllm.Usage{Input: 190000, Output: 20}})
	evs = turnEvents(t, ws, generate(t, ws, tidB, model, "ct-c4-b-go"), tidB)
	if indexOf(evs, 0, isType("generation_completed")) < 0 {
		t.Fatalf("turn B did not complete; types %v", evTypes(evs))
	}
	note(evs)
	r.line("thread B")
	r.events(evs, window)
	r.rows(c, tidB, compactedTokens)
	request("B step 1", func(q *mockllm.Request) bool { return q.Stream && q.HasToolResult("call_ct_c4_b") })

	// The archives, oldest first per thread.
	for _, tid := range []string{tidA, tidB} {
		dir := filepath.Join(home, ".config", "alma", "compaction-archive", tid)
		files, _ := filepath.Glob(filepath.Join(dir, "*.md"))
		sort.Strings(files)
		for i, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			label := "A"
			if tid == tidB {
				label = "B"
			}
			r.line("archive %s %d %s", label, i+1, c4Norm(strings.ReplaceAll(string(b), tid, "<thread>")))
		}
	}
	out := make([]string, len(r.lines))
	for i, l := range r.lines {
		out[i] = strings.NewReplacer(tidA, "<threadA>", tidB, "<threadB>").Replace(l)
	}
	goldenCompare(t, "c4-apply.golden.txt", out)
}
