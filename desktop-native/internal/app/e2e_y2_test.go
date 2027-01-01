//go:build e2e

package app

// origin abd7de98..8a708b01 against a real 8a708b01 server (alma-srv-o7):
//   - TestE2EY2Notice: the approval notice's folded Details (6e14bf08);
//   - TestE2EY2Compacting: the Compacting typing row, its result chip, and
//     the connect-time generating_snapshot `compacting` list clearing a
//     stuck state (8a9cf0d6);
//   - TestE2EY2Retry: a retry hides the retried reply at once behind the
//     typing row (retryingMessageId), whose orb follows the analysis
//     stage (LoadingOrb kinds);
//   - TestE2EY2ThinkingBinding: a thinking-block binding refusal shows as
//     the plain message, not the provider text (b4d6ced9).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

const y2BindingErr = `messages.5.content.0: Invalid signature in thinking block. The block is bound to a different conversation. Remove the block, or set 'thinking.block_binding.prefix_mismatch_behavior' to "drop_block".`

// y2LLM is the fake model: every call waits summaryDelay (to hold a
// compaction open), then answers, or refuses a streamed call like
// Anthropic's binding check while bindErr is set.
type y2LLM struct {
	url          string
	bindErr      atomic.Bool
	summaryDelay atomic.Int64
	streams      atomic.Int32
}

func y2FakeLLM(t *testing.T) *y2LLM {
	l := &y2LLM{}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"object":"list","data":[{"id":"fake-1","object":"model"}]}`)
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Stream bool `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		// The summary call may be streamed or not: hold both. Lowering
		// summaryDelay releases a call already held.
		for start := time.Now(); time.Since(start) < time.Duration(l.summaryDelay.Load()); {
			time.Sleep(20 * time.Millisecond)
		}
		if !req.Stream {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"x","object":"chat.completion","created":1,"model":"fake-1","choices":[{"index":0,"message":{"role":"assistant","content":"Summary: the user and the assistant discussed the build at length."},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
			return
		}
		l.streams.Add(1)
		if l.bindErr.Load() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			b, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]any{"type": "invalid_request_error", "message": y2BindingErr}})
			w.Write(b)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		for _, wd := range strings.SplitAfter("A short answer.", " ") {
			d, _ := json.Marshal(wd)
			fmt.Fprintf(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"fake-1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":%s},\"finish_reason\":null}]}\n\n", d)
			fl.Flush()
		}
		fmt.Fprint(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"fake-1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		fl.Flush()
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	l.url = "http://" + ln.Addr().String() + "/v1"
	return l
}

type y2Env struct {
	t    *testing.T
	base string
	a    *App
	p    *pump
	tt   *ui.Tester
	llm  *y2LLM
}

func y2Start(t *testing.T, seed string) *y2Env {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	llm := y2FakeLLM(t)
	ctx := context.Background()
	body, _ := json.Marshal(map[string]any{
		"id": "fake", "name": "Fake", "type": "custom", "apiKey": "x", "baseURL": llm.url,
		"enabled": true, "models": []string{"fake-1"}, "apiFormat": "openai-chat",
	})
	resp, err := http.Post(base+"/api/providers", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	c := api.NewClient(base)
	if err := c.UpdateSettings(ctx, map[string]any{
		"chat":       map[string]any{"defaultModel": "fake:fake-1"},
		"onboarding": map[string]any{"dismissed": true, "permissionsDismissed": true},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ImportData(ctx, map[string]any{"version": 1, "data": json.RawMessage(seed)}); err != nil {
		t.Fatal(err)
	}
	e := &y2Env{t: t, base: base, llm: llm, p: &pump{ch: make(chan func(), 4096)}}
	e.a = New()
	e.a.post = e.p.post
	e.tt = ui.NewTester(e.a.View, 1280, 800)
	e.tt.SetScale(2)
	e.a.Connect(base)
	e.until("connect", 20*time.Second, func() bool {
		return e.a.connected && e.a.threadsReady && len(e.a.models) > 0 && e.a.defaultModel != ""
	})
	return e
}

// frame runs posted work, then one frame on the tester's clock.
func (e *y2Env) frame() {
	for {
		select {
		case fn := <-e.p.ch:
			fn()
			continue
		default:
		}
		break
	}
	e.tt.Advance(8 * time.Millisecond)
	e.tt.Frame()
	time.Sleep(2 * time.Millisecond)
}

func (e *y2Env) until(what string, d time.Duration, cond func() bool) {
	e.t.Helper()
	for end := time.Now().Add(d); !cond(); e.frame() {
		if time.Now().After(end) {
			e.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// settle lets motion finish on the tester's clock.
func (e *y2Env) settle() {
	e.tt.Move(1200, 20)
	for i := 0; i < 60; i++ {
		e.frame()
	}
}

func (e *y2Env) has(s string) bool {
	_, ok := e.tt.Find(s)
	return ok
}

func (e *y2Env) hasPrefix(s string) bool {
	for _, x := range e.tt.Texts() {
		if strings.HasPrefix(x, s) {
			return true
		}
	}
	return false
}

// both shoots the current state in light and dark.
func (e *y2Env) both(name string) {
	for _, dark := range []bool{false, true} {
		scheme := "light"
		if dark {
			scheme = "dark"
		}
		e.a.themeSetting = scheme
		e.tt.SetDark(dark)
		e.settle()
		shot(e.t, e.tt, "y2-"+scheme+"-"+name)
	}
	e.a.themeSetting = "light"
	e.tt.SetDark(false)
}

// snapshot is the generating_snapshot a client gets on a fresh /ws/threads
// connection: what the app sees when its socket reconnects.
func (e *y2Env) snapshot() api.Event {
	ch := make(chan api.Event, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &api.Socket{URL: api.NewClient(e.base).WSURL("/ws/threads")}
	s.OnEvent = func(ev api.Event) {
		if ev.Type == "generating_snapshot" {
			select {
			case ch <- ev:
			default:
			}
		}
	}
	go s.Run(ctx)
	select {
	case ev := <-ch:
		return ev
	case <-time.After(10 * time.Second):
		e.t.Fatal("no generating_snapshot on connect")
	}
	return api.Event{}
}

const y2Action = "Open PR: cd /tmp/alma && cat > /tmp/body.md <<'EOF'\n## 问题\n\n```\nNo Picture yet\n```\nEOF\ngh pr create --title \"fix(attachments): keep remote-workspace copies out of the repo\" --body-file /tmp/body.md"

func y2NoticeSeed() string {
	meta := func(status string) string {
		b, _ := json.Marshal(map[string]any{"personal": map[string]any{"type": "approval", "approvalId": "ap-" + status, "status": status, "action": y2Action, "category": "send"}})
		return string(b)
	}
	return `{"threads": [{"id": "y2-n", "title": "Notices", "model": "fake:fake-1", "metadata": {"activePath": ["y2-n1", "y2-n2", "y2-n3"]}, "createdAt": "2026-11-05T10:00:00.000Z", "updatedAt": "2026-11-05T10:00:20.000Z", "messages": [
 {"id": "y2-n1", "role": "user", "parts": [{"type": "text", "text": "Open the PR for the attachment fix"}], "_parentId": null, "_depth": 0, "_metadata": {}, "_createdAt": "2026-11-05T10:00:00.000Z"},
 {"id": "y2-n2", "role": "assistant", "parts": [{"type": "text", "text": "Held for your approval: Open PR for the attachment fix.", "state": "done"}], "_parentId": "y2-n1", "_depth": 1, "_metadata": ` + meta("approved") + `, "_createdAt": "2026-11-05T10:00:02.000Z"},
 {"id": "y2-n3", "role": "assistant", "parts": [{"type": "text", "text": "Held for your approval: Open PR for the attachment fix.", "state": "done"}], "_parentId": "y2-n2", "_depth": 2, "_metadata": ` + meta("pending") + `, "_createdAt": "2026-11-05T10:00:04.000Z"}]}]}`
}

func y2Has(tt *ui.Tester, sub string) bool {
	_, ok := findContaining(tt, sub)
	return ok
}

// y2Rows keeps one rect per line: a button's label and its text both match.
func y2Rows(rs []ui.Rect) []ui.Rect {
	var out []ui.Rect
	for _, r := range rs {
		dup := false
		for _, o := range out {
			if r.Y+r.H/2 > o.Y && r.Y+r.H/2 < o.Y+o.H {
				dup = true
			}
		}
		if !dup {
			out = append(out, r)
		}
	}
	return out
}

func TestE2EY2Notice(t *testing.T) {
	e := y2Start(t, y2NoticeSeed())
	defer e.a.Close()
	e.a.openThread("y2-n")
	e.until("notice thread", 15*time.Second, func() bool {
		ts := e.a.states["y2-n"]
		return ts != nil && ts.data != nil && len(ts.data.Messages) == 3 && e.has("Approve")
	})
	e.settle()
	if n := len(y2Rows(e.tt.FindAll("Details"))); n != 2 {
		t.Fatalf("Details toggles: %d, want 2 (pending and decided)", n)
	}
	if e.hasPrefix("Open PR: cd /tmp/alma && cat > /tmp/body.md <<'EOF'\n") {
		t.Fatal("the held call shows before Details is opened")
	}
	if !e.has("Approved. The run is continuing.") || !e.has("Decline") {
		t.Fatal("status / buttons missing")
	}
	e.both("notice-folded")

	// Open the pending one (the lower toggle).
	all := y2Rows(e.tt.FindAll("Details"))
	r := all[0]
	for _, x := range all {
		if x.Y > r.Y {
			r = x
		}
	}
	e.tt.Move(r.X+r.W/2, r.Y+r.H/2)
	e.settle()
	e.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	e.until("held call shown", 5*time.Second, func() bool { return e.has(y2Action) })
	e.both("notice-open")
	if len(y2Rows(e.tt.FindAll(y2Action))) != 1 {
		t.Fatal("opening one notice opened both")
	}
	// Approve still there under it.
	if !e.has("Approve") {
		t.Fatal("Approve gone after opening Details")
	}
	// The decided one opens too.
	all = y2Rows(e.tt.FindAll("Details"))
	r = all[0]
	for _, x := range all {
		if x.Y < r.Y {
			r = x
		}
	}
	e.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	e.until("both open", 5*time.Second, func() bool { return len(y2Rows(e.tt.FindAll(y2Action))) == 2 })
	e.both("notice-both-open")
	// And it folds again.
	e.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	e.until("folded again", 5*time.Second, func() bool { return len(y2Rows(e.tt.FindAll(y2Action))) == 1 })
}

func y2CompactSeed() string {
	var msgs []string
	var path []string
	long := strings.Repeat("The build broke again after the dependency bump, and we went through the logs line by line to find the cause. ", 6)
	parent := "null"
	for i := 0; i < 16; i++ {
		id := fmt.Sprintf("y2-c%02d", i)
		role, text := "user", fmt.Sprintf("Question %d: %s", i/2+1, long)
		extra := `"_metadata": {}`
		if i%2 == 1 {
			role, text = "assistant", fmt.Sprintf("Answer %d: %s", i/2+1, long)
			extra = `"_metadata": {"model": "fake:fake-1"}`
		}
		tb, _ := json.Marshal(text)
		msgs = append(msgs, fmt.Sprintf(`{"id": %q, "role": %q, "parts": [{"type": "text", "text": %s, "state": "done"}], "_parentId": %s, "_depth": %d, %s, "_createdAt": "2026-11-05T10:%02d:00.000Z"}`,
			id, role, tb, parent, i, extra, i))
		path = append(path, `"`+id+`"`)
		parent = `"` + id + `"`
	}
	return `{"threads": [{"id": "y2-c", "title": "Long build talk", "model": "fake:fake-1", "metadata": {"activePath": [` + strings.Join(path, ",") +
		`]}, "createdAt": "2026-11-05T10:00:00.000Z", "updatedAt": "2026-11-05T10:16:00.000Z", "messages": [` + strings.Join(msgs, ",\n") + `]}]}`
}

func TestE2EY2Compacting(t *testing.T) {
	e := y2Start(t, y2CompactSeed())
	defer e.a.Close()
	e.a.openThread("y2-c")
	e.until("thread", 15*time.Second, func() bool {
		ts := e.a.states["y2-c"]
		return ts != nil && ts.data != nil && len(ts.data.Messages) == 16
	})
	e.settle()
	if e.has("Compacting context...") {
		t.Fatal("typing row before any compaction")
	}

	// A manual compaction whose summary takes a while.
	e.llm.summaryDelay.Store(int64(20 * time.Second))
	done := make(chan *api.CVCompactResult, 1)
	go func() {
		res, err := api.NewClient(e.base).CVCompact(context.Background(), "y2-c", "fake:fake-1")
		if err != nil {
			t.Logf("compact: %v", err)
		}
		done <- res
	}()
	e.until("Compacting row", 10*time.Second, func() bool { return e.a.cv.compacting && e.has("Compacting context...") })

	// The phone that missed context_compaction_started: a reconnect's
	// snapshot names the thread.
	e.a.cv.compacting = false
	e.frame()
	snap := e.snapshot()
	if !strings.Contains(string(snap.Data), `"compacting":["y2-c"]`) {
		t.Fatalf("snapshot mid-compaction: %s", snap.Data)
	}
	e.a.handleEvent(snap)
	e.frame()
	if !e.a.cv.compacting || !e.has("Compacting context...") {
		t.Fatal("snapshot did not bring Compacting back")
	}
	e.both("compacting")

	var res *api.CVCompactResult
	e.until("compaction done", 60*time.Second, func() bool {
		select {
		case res = <-done:
		default:
		}
		return res != nil && !e.a.cv.compacting
	})
	t.Logf("compacted: %+v", *res)
	e.until("result chip", 5*time.Second, func() bool { return e.a.y2.info != nil && y2Has(e.tt, "messages compacted") })
	// The chip's rich tooltip (title over the muted saved line) and its
	// help cursor. The tester's frames are slow on the wall clock, so the
	// 5s auto-hide is held off (a stale seq) and re-armed afterwards.
	e.a.y2.seq++
	// The list glides the new footer into view first.
	var chip ui.Rect
	e.until("chip in view", 3*time.Second, func() bool {
		chip, _ = findContaining(e.tt, "messages compacted")
		return chip.W > 0
	})
	// The pointer goes to the chip once it has stopped moving.
	for still := 0; still < 5; e.frame() {
		if r, _ := findContaining(e.tt, "messages compacted"); r.H == chip.H && r.Y-chip.Y < 0.2 && chip.Y-r.Y < 0.2 {
			still++
		} else {
			chip, still = r, 0
		}
	}
	for _, dark := range []bool{false, true} {
		e.a.themeSetting = map[bool]string{false: "light", true: "dark"}[dark]
		e.tt.SetDark(dark)
		e.tt.Move(chip.X+chip.W/2, chip.Y+chip.H/2)
		for end := time.Now().Add(3 * time.Second); !y2Has(e.tt, "Saved ~"); e.frame() {
			if time.Now().After(end) {
				t.Fatalf("no tooltip: info=%v chip=%+v cursor=%v texts=%q", e.a.y2.info, chip, e.tt.Cursor(), e.tt.Texts())
			}
		}
		for i := 0; i < 20; i++ {
			e.frame()
		}
		if e.tt.Cursor() != ui.CursorHelp {
			t.Fatalf("dark=%v chip cursor %v, want help (%v)", dark, e.tt.Cursor(), ui.CursorHelp)
		}
		scheme := map[bool]string{false: "light", true: "dark"}[dark]
		shot(t, e.tt, "y2-"+scheme+"-compacted-tooltip")
	}
	e.a.themeSetting = "light"
	e.tt.SetDark(false)
	e.both("compacted")
	e.a.y2SetInfo(e.a.y2.info)

	// The phone that missed context_compacted: stuck until the reconnect
	// snapshot (now empty) clears it.
	e.a.cv.compacting = true
	e.frame()
	snap = e.snapshot()
	if !strings.Contains(string(snap.Data), `"compacting":[]`) {
		t.Fatalf("snapshot after compaction: %s", snap.Data)
	}
	e.a.handleEvent(snap)
	e.frame()
	if e.a.cv.compacting || e.has("Compacting context...") {
		t.Fatal("stuck Compacting survived the snapshot")
	}
	// The result chip hides itself after 5s.
	// (The list's own compaction marker keeps its "Context Compacted".)
	e.until("chip hides", 10*time.Second, func() bool { return e.a.y2.info == nil && !y2Has(e.tt, "messages compacted") })
}

func TestE2EY2ThinkingBinding(t *testing.T) {
	e := y2Start(t, `{"threads": []}`)
	defer e.a.Close()
	e.llm.bindErr.Store(true)
	e.a.send("Carry on with the release")
	e.until("error banner", 60*time.Second, func() bool {
		ts := e.a.states[e.a.current]
		return ts != nil && ts.lastError != ""
	})
	ts := e.a.states[e.a.current]
	t.Logf("streams=%d error=%q", e.llm.streams.Load(), ts.lastError)
	if ts.lastError != y2ThinkingBindingMessage {
		t.Fatalf("banner text %q", ts.lastError)
	}
	e.until("banner shown", 5*time.Second, func() bool { return e.has(y2ThinkingBindingMessage) })
	e.both("binding-error")
}

func TestE2EY2Retry(t *testing.T) {
	const old = "The old answer that the retry replaces."
	e := y2Start(t, `{"threads": [{"id": "y2-r", "title": "Retry", "model": "fake:fake-1", "metadata": {"activePath": ["y2-r1", "y2-r2"]}, "createdAt": "2026-11-05T10:00:00.000Z", "updatedAt": "2026-11-05T10:00:02.000Z", "messages": [
 {"id": "y2-r1", "role": "user", "parts": [{"type": "text", "text": "Summarize the release notes"}], "_parentId": null, "_depth": 0, "_metadata": {}, "_createdAt": "2026-11-05T10:00:00.000Z"},
 {"id": "y2-r2", "role": "assistant", "parts": [{"type": "text", "text": "`+old+`", "state": "done"}], "_parentId": "y2-r1", "_depth": 1, "_metadata": {"model": "fake:fake-1"}, "_createdAt": "2026-11-05T10:00:02.000Z"}]}]}`)
	defer e.a.Close()
	e.a.openThread("y2-r")
	e.until("thread", 15*time.Second, func() bool { return e.has(old) })
	e.settle()

	e.llm.summaryDelay.Store(int64(10 * time.Minute))
	e.a.regenerate("y2-r", "y2-r2")
	e.frame()
	if e.has(old) || !e.has("Thinking...") {
		t.Fatalf("retry start: old shown %v, typing %v", e.has(old), e.has("Thinking..."))
	}
	if !e.a.states["y2-r"].ledger.IsPendingReplacement("y2-r2") {
		t.Fatal("retried message not marked as a pending replacement")
	}
	e.both("retrying")

	// The orb follows the stage that names the label.
	ev := func(typ, stage, msg string) {
		b, _ := json.Marshal(map[string]any{"threadId": "y2-r", "stage": stage, "message": msg})
		e.a.handleEvent(api.Event{Type: typ, Data: b})
		e.frame()
	}
	ev("memory_retrieval_progress", "retrieving", "Searching memories")
	if _, k, _ := e.a.y2Typing(); k != y2OrbSearchingMemory || !e.has("Retrieving memories...") {
		t.Fatal("memory stage")
	}
	e.both("orb-memory")
	ev("memory_retrieval_progress", "done", "")
	ev("skill_analysis_progress", "analyzing", "Choosing skills...")
	if _, k, _ := e.a.y2Typing(); k != y2OrbChoosingSkills || !e.has("Choosing skills...") {
		t.Fatal("skill stage")
	}
	e.both("orb-skills")
	ev("skill_analysis_progress", "ready", "Selected 1 skill")
	ev("tool_analysis_progress", "analyzing", "Choosing tools...")
	if _, k, _ := e.a.y2Typing(); k != y2OrbChoosingTools || !e.has("Choosing tools...") {
		t.Fatal("tool stage")
	}
	e.both("orb-tools")

	// The replacement lands: one row, no typing row, the retry over.
	e.llm.summaryDelay.Store(0)
	e.until("replacement", 60*time.Second, func() bool {
		return e.has("A short answer.") && !e.has("Thinking...") && !e.a.generating["y2-r"] && e.a.redoOf(e.a.states["y2-r"]) == nil
	})
	if e.has(old) {
		t.Fatal("the old answer came back")
	}
	// The mark is cleared by completion only when it lands while retrying;
	// when the replacement removed the message first, Chat.tsx leaves it to
	// self-expire (both orders are in TestY2Retry).
	t.Logf("pending mark after completion: %v", e.a.states["y2-r"].ledger.IsPendingReplacement("y2-r2"))
	e.both("retried")
}
