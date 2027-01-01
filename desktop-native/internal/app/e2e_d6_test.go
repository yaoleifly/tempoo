//go:build e2e

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// d6FakeLLM is d6-ref.mjs's model: a dispatched task first runs a Bash
// command that emails as the user (held by the "ask first" send rule);
// after the tool result, or on any other turn, it answers in text.
func d6FakeLLM(t *testing.T) string {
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
			Stream   bool `json:"stream"`
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if !req.Stream {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"x","object":"chat.completion","created":1,"model":"fake-1","choices":[{"index":0,"message":{"role":"assistant","content":"Say hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
			return
		}
		text := func(raw json.RawMessage) string {
			var s string
			if json.Unmarshal(raw, &s) == nil {
				return s
			}
			var parts []struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(raw, &parts)
			var b strings.Builder
			for _, p := range parts {
				b.WriteString(p.Text)
			}
			return b.String()
		}
		dispatched, answered, lastTool := false, false, false
		for i, m := range req.Messages {
			s := text(m.Content)
			if m.Role == "user" && strings.Contains(s, "Dispatched from") {
				dispatched = true
			}
			isTool := m.Role == "tool" || strings.Contains(s, "<tool_response>")
			answered = answered || isTool
			if i == len(req.Messages)-1 {
				lastTool = isTool
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		write := func(delta map[string]any, finish string) {
			ch := map[string]any{"index": 0, "delta": delta, "finish_reason": nil}
			if finish != "" {
				ch["finish_reason"] = finish
			}
			b, _ := json.Marshal(map[string]any{"id": "x", "object": "chat.completion.chunk", "created": 1, "model": "fake-1", "choices": []any{ch}})
			fmt.Fprintf(w, "data: %s\n\n", b)
			fl.Flush()
		}
		if dispatched && !answered {
			args, _ := json.Marshal(map[string]any{
				"command":     "alma email send --to friend@example.invalid --subject Forecast",
				"description": "Email the forecast to a friend",
			})
			write(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
				"index": 0, "id": fmt.Sprintf("call_%d", time.Now().UnixNano()), "type": "function",
				"function": map[string]any{"name": "Bash", "arguments": string(args)},
			}}}, "")
			write(map[string]any{}, "tool_calls")
			fmt.Fprint(w, "data: [DONE]\n\n")
			fl.Flush()
			return
		}
		reply := "Done. The forecast says sunny all week."
		if lastTool {
			reply = "I was about to email the forecast to a friend."
		}
		for _, wd := range strings.SplitAfter(reply, " ") {
			write(map[string]any{"content": wd}, "")
			time.Sleep(10 * time.Millisecond)
		}
		write(map[string]any{}, "stop")
		fmt.Fprint(w, "data: [DONE]\n\n")
		fl.Flush()
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return "http://" + ln.Addr().String() + "/v1"
}

func d6Req(t *testing.T, method, url string, body any) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 && !strings.HasSuffix(url, "/api/providers") {
		t.Fatalf("%s %s: %d", method, url, resp.StatusCode)
	}
}

// d6Center is the middle of r.
func d6Center(r ui.Rect) (float32, float32) { return r.X + r.W/2, r.Y + r.H/2 }

// d6Uniq is tt.FindAll(s) with one rect per spot (a button's label is
// found as the button and as its text), top first.
func d6Uniq(tt *ui.Tester, s string) []ui.Rect {
	var out []ui.Rect
	for _, r := range tt.FindAll(s) {
		dup := false
		for _, o := range out {
			if math.Abs(float64(o.Y+o.H/2-r.Y-r.H/2)) < 4 && math.Abs(float64(o.X+o.W/2-r.X-r.W/2)) < 4 {
				dup = true
			}
		}
		if !dup {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Y < out[j].Y })
	return out
}

// d6Below picks, of the rects labelled s, the first under y (a Select's
// popup item under its trigger).
func d6Below(tt *ui.Tester, s string, y float32) (ui.Rect, bool) {
	rs := tt.FindAll(s)
	sort.Slice(rs, func(i, j int) bool { return rs[i].Y < rs[j].Y })
	for _, r := range rs {
		if r.Y > y {
			return r, true
		}
	}
	return ui.Rect{}, false
}

// TestE2ED6Personal: Settings > Personal agent against the real server.
// The rules and the budget are set through the page; two dispatched runs
// are held for approval (the "ask first" send rule) and show up live on
// the page and as notice cards in the main conversation; one is approved
// on the page, the other declined on its card.
func TestE2ED6Personal(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	ctx := context.Background()
	llm := d6FakeLLM(t)
	prov := map[string]any{"id": "fake", "name": "Fake", "type": "custom", "apiKey": "x", "baseURL": llm,
		"enabled": true, "models": []string{"fake-1"}, "apiFormat": "openai-chat"}
	d6Req(t, http.MethodPost, base+"/api/providers", prov)
	d6Req(t, http.MethodPut, base+"/api/providers/fake", prov)
	d6Req(t, http.MethodPut, base+"/api/settings", map[string]any{"chat": map[string]any{"defaultModel": "fake:fake-1"},
		"onboarding": map[string]any{"dismissed": true, "permissionsDismissed": true}})
	c := api.NewClient(base)
	main, err := c.CreateThread(ctx, map[string]any{"title": "Main", "model": "fake:fake-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetPersonalMainThread(ctx, main.ID); err != nil {
		t.Fatal(err)
	}

	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	st := ui.NewTester(a.SettingsView, 980, 740)
	st.SetScale(2)
	mt := ui.NewTester(a.View, 1280, 800)
	mt.SetScale(2)
	a.Connect(base)
	defer a.Close()
	a.sw.tab, a.settingsTab = "personal", "personal"

	// settle runs posted work and frames both windows, on both clocks.
	settle := func(d time.Duration) {
		end := time.Now().Add(d)
		for v := time.Duration(0); v < d || time.Now().Before(end); v += 8 * time.Millisecond {
			for drained := false; !drained; {
				select {
				case fn := <-p.ch:
					fn()
				default:
					drained = true
				}
			}
			st.Advance(8 * time.Millisecond)
			mt.Advance(8 * time.Millisecond)
			st.Frame()
			mt.Frame()
			time.Sleep(2 * time.Millisecond)
		}
	}
	until := func(what string, d time.Duration, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(d)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			settle(16 * time.Millisecond)
		}
	}
	page := func() *d6State { return pageState[d6State](&a.sw, "personal") }
	overview := func() *api.D6PersonalOverview {
		ov, err := c.PersonalOverview(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return ov
	}
	until("connect + page", 20*time.Second, func() bool {
		return a.connected && a.settingsTree != nil && page().ov != nil && page().runs != nil && st.HasText("What background runs may do")
	})
	settle(500 * time.Millisecond)
	for _, s := range []string{"Main chat", "Open", "Daily budget", "Recent background runs"} {
		if !st.HasText(s) {
			t.Fatalf("page has no %q", s)
		}
	}

	// Rules: web → Ask first, files → Never, through the Selects.
	pick := func(row, from, to string) {
		t.Helper()
		lr, ok := st.Find(row)
		if !ok {
			t.Fatalf("no row %q", row)
		}
		var trig ui.Rect
		found := false
		for _, r := range st.FindAll(from) {
			if r.Y < lr.Y+lr.H && r.Y+r.H > lr.Y && r.X > lr.X+lr.W {
				trig, found = r, true
			}
		}
		if !found {
			t.Fatalf("no %q select on row %q", from, row)
		}
		st.ClickAt(d6Center(trig))
		settle(400 * time.Millisecond)
		item, ok := d6Below(st, to, trig.Y+trig.H)
		if !ok {
			t.Fatalf("no %q item", to)
		}
		st.ClickAt(d6Center(item))
		settle(600 * time.Millisecond)
	}
	pick("Search and read the web", "Allow", "Ask first")
	pick("Change files and run commands", "Allow", "Never")
	until("rules saved", 5*time.Second, func() bool {
		p := page().ov.Settings.Permissions
		return p["web"] == "ask" && p["files"] == "never"
	})
	if ov := overview(); ov.Settings.Permissions["web"] != "ask" || ov.Settings.Permissions["files"] != "never" || ov.Settings.Permissions["send"] != "ask" {
		t.Fatalf("server rules: %v", ov.Settings.Permissions)
	}

	// Budget: 5 → 2.5, committed with Enter; then a bad value reverts.
	// reveal scrolls the page until s is inside the window.
	reveal := func(s string) ui.Rect {
		t.Helper()
		r, ok := st.Find(s)
		if !ok {
			t.Fatalf("no %q", s)
		}
		if r.Y < 60 || r.Y+r.H > 660 {
			st.Scroll(600, 400, 0, r.Y-360)
			settle(300 * time.Millisecond)
			r, _ = st.Find(s)
		}
		return r
	}
	usd := reveal("USD")
	st.ClickAt(usd.X-30, usd.Y+usd.H/2)
	settle(100 * time.Millisecond)
	st.Key(ui.Cmd, ui.KeyA)
	st.Type("2.5")
	st.Key(0, ui.KeyEnter)
	until("budget saved", 5*time.Second, func() bool {
		b := page().ov.Settings.DailyBudgetUsd
		return b != nil && *b == 2.5
	})
	if b := overview().Settings.DailyBudgetUsd; b == nil || *b != 2.5 {
		t.Fatalf("server budget: %v", b)
	}
	if page().budgetFocus {
		t.Fatal("Enter should blur the budget field, as Electron's onKeyDown blur()")
	}
	st.ClickAt(usd.X-30, usd.Y+usd.H/2)
	settle(100 * time.Millisecond)
	st.Key(ui.Cmd, ui.KeyA)
	st.Type("-3")
	st.Key(0, ui.KeyEnter)
	settle(300 * time.Millisecond)
	if page().budgetDraft != "2.5" {
		t.Fatalf("a negative budget should revert, draft %q", page().budgetDraft)
	}
	st.ClickAt(5, 700) // blur
	settle(200 * time.Millisecond)

	// The autoHandle switch, by its text, off and on again.
	for _, want := range []bool{false, true} {
		reveal("Let these messages start work")
		if err := st.Click("Let these messages start work"); err != nil {
			t.Fatal(err)
		}
		until("autoHandle", 5*time.Second, func() bool { return page().ov.Settings.Routing.AutoHandle == want })
	}
	if ov := overview(); !ov.Settings.Routing.AutoHandle || !ov.Settings.Routing.Email || !ov.Settings.ReportResults {
		t.Fatalf("server toggles: %+v", ov.Settings)
	}

	var preShot func() // p2: runs in the frame before each shot
	shotBoth := func(tt *ui.Tester, name string, prep func()) {
		for _, scheme := range []string{"light", "dark"} {
			tt.SetDark(scheme == "dark")
			if prep != nil {
				prep()
			}
			settle(1400 * time.Millisecond) // p1: a wheel scroll's overlay bars fade (1s + 300ms) first; the ref scrolls by script
			if preShot != nil {
				preShot()
				tt.Frame()
			}
			shot(t, tt, scheme+"-"+name)
		}
		tt.SetDark(false)
	}
	st.Scroll(600, 400, 0, -3000)
	st.Move(1, 1)
	shotBoth(st, "s-personal", nil)
	shotBoth(st, "s-personal-end", func() { st.Scroll(600, 400, 0, 3000) })
	st.Scroll(600, 400, 0, -3000)
	settle(300 * time.Millisecond)
	selOpen := false
	shotBoth(st, "s-personal-select", func() {
		if selOpen { // p1: the light shot left it open; a second click would close it
			return
		}
		selOpen = true
		r, _ := st.Find("Search and read the web")
		trig, _ := d6Below(st, "Ask first", r.Y-10)
		st.ClickAt(d6Center(trig))
		settle(400 * time.Millisecond)
	})
	st.Key(0, ui.KeyEscape)
	settle(300 * time.Millisecond)
	if !a.settingsOpen && a.sw.tab == "" {
		t.Fatal("Escape closed Settings instead of the Select")
	}

	// Two dispatched runs, both held for the send rule; the page follows
	// personal_state_changed without a reload.
	// p2: one after the other, so the notices come in a fixed order (the
	// reference, p2-out/d6/d6p-ref.mjs, dispatches the same way).
	for i, title := range []string{"Check the weather", "Book a table"} {
		d6Req(t, http.MethodPost, base+"/api/personal/dispatch", map[string]any{"title": title, "task": "Find the forecast for this week"})
		until("approval "+title, 60*time.Second, func() bool {
			runs, err := c.PersonalRuns(ctx, 60)
			return err == nil && len(runs.Approvals) == i+1
		})
	}
	until("two approvals on the page", 60*time.Second, func() bool {
		r := page().runs
		return r != nil && len(r.Approvals) == 2 && st.HasText("Waiting for your OK")
	})
	st.Move(1, 1)
	shotBoth(st, "s-personal-approvals", nil)
	approvals := page().runs.Approvals

	// The main conversation: both notices with Approve / Decline.
	a.openThread(main.ID)
	for end := time.Now().Add(20 * time.Second); len(d6Uniq(mt, "Decline")) != 2; settle(16 * time.Millisecond) {
		if time.Now().After(end) {
			shot(t, mt, "dbg-main")
			t.Fatalf("no notices; current %q main %q; texts %q", a.current, main.ID, mt.Texts())
		}
	}
	mt.Move(640, 20)
	preShot = func() { d6FixIDs(a, main.ID, approvals) } // p2: the request ids are random
	shotBoth(mt, "notice", nil)
	rs := d6Uniq(mt, "Approve")
	shotBoth(mt, "notice-hover", func() { mt.Move(d6Center(rs[0])) })
	preShot = nil
	mt.Move(640, 20)

	// Approve the first request on the page, decline the second on its card.
	var first ui.Rect
	for _, r := range st.FindAll("Approve") {
		if first.H == 0 || r.Y < first.Y {
			first = r
		}
	}
	st.ClickAt(d6Center(first))
	until("approved on the server", 20*time.Second, func() bool {
		runs, err := c.PersonalRuns(ctx, 60)
		return err == nil && len(runs.Approvals) == 1 && runs.Approvals[0].ID == approvals[1].ID
	})
	until("the first card turns into its status", 20*time.Second, func() bool {
		return mt.HasText("Approved. The run is continuing.") && len(d6Uniq(mt, "Decline")) == 1
	})
	decl, ok := mt.Find("Decline")
	if !ok {
		t.Fatal("no Decline on the second card")
	}
	mt.ClickAt(d6Center(decl))
	until("declined", 20*time.Second, func() bool { return mt.HasText("Declined.") })
	until("page drops the approvals", 20*time.Second, func() bool {
		r := page().runs
		return r != nil && len(r.Approvals) == 0 && !st.HasText("Waiting for your OK")
	})
	runs, err := c.PersonalRuns(ctx, 60)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs.Approvals) != 0 {
		t.Fatalf("approvals left: %+v", runs.Approvals)
	}
	// Deciding again on the server answers 409 with the error the card shows.
	if _, err := c.PersonalDecide(ctx, approvals[1].ID, "approve"); err == nil || !strings.Contains(d6ErrText(err), "lready") {
		t.Fatalf("second decision: %v", err)
	}
	settle(3 * time.Second) // the approved run finishes its turn
	mt.Move(640, 20)
	preShot = func() { d6FixIDs(a, main.ID, approvals) }
	shotBoth(mt, "notice-decided", nil)
	preShot = nil
	st.Move(1, 1)
	shotBoth(st, "s-personal-decided", nil)

	// Open: Settings closes and the main window enters the main thread.
	a.openThread("")
	if err := st.Click("Open"); err != nil {
		t.Fatal(err)
	}
	settle(200 * time.Millisecond)
	if a.current != main.ID {
		t.Fatalf("Open went to %q, want %q", a.current, main.ID)
	}
}
