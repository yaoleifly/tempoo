//go:build e2e

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// Quote on select (Discord: soulz, 2026-11-27): selecting text in a reply,
// or triple-clicking a line, offers to quote it into the composer.

// qsReply is a reply with the blocks a selection runs into: a plain
// paragraph, a link, CJK prose, a list with inline code, a code block and a
// table.
const qsReply = "The quick brown fox jumps over the lazy dog near the river bank at dawn.\n\n" +
	"See [the selection docs](https://example.com/docs/selection/quote) before you change how quoting works.\n\n" +
	"我发现对话里的选中回复批注能力经常失效，需要参考桌面端的方案修复。\n\n" +
	"- First list item about quoting text\n" +
	"- Second list item with `inline_code()` and **bold words**\n\n" +
	"```go\nfunc main() {\n\tfmt.Println(\"quote me\")\n}\n```\n\n" +
	"| Column A | Column B |\n|---|---|\n| alpha cell | beta cell |\n"

const qsPad = "This sentence pads the answer so the list can scroll. "

func qsSeed() string {
	reply, _ := json.Marshal(qsReply)
	th := `{"id": "qs-t", "title": "Quote select", "model": "fake:fake-1", "metadata": {"activePath": ["qs-u", "qs-a"]}, "createdAt": "2026-11-27T09:00:00.000Z", "updatedAt": "2026-11-27T09:00:20.000Z", "messages": [` +
		`{"id": "qs-u", "role": "user", "parts": [{"type": "text", "text": "How does the selection pill work in this window?"}], "_parentId": null, "_depth": 0, "_metadata": {}, "_createdAt": "2026-11-27T09:00:00.000Z"}, ` +
		`{"id": "qs-a", "role": "assistant", "parts": [{"type": "step-start"}, {"type": "text", "text": ` + string(reply) + `, "state": "done"}], "_parentId": "qs-u", "_depth": 1, "_metadata": {"model": "fake:fake-1"}, "_createdAt": "2026-11-27T09:00:02.000Z"}]}`
	var msgs, ids []string
	parent := "null"
	for i := 0; i < 8; i++ {
		u, r := fmt.Sprintf("ql-u%d", i), fmt.Sprintf("ql-a%d", i)
		msgs = append(msgs, fmt.Sprintf(`{"id": "%s", "role": "user", "parts": [{"type": "text", "text": "Question number %d about the long thread?"}], "_parentId": %s, "_depth": %d, "_metadata": {}, "_createdAt": "2026-11-27T09:00:%02d.000Z"}`, u, i, parent, 2*i, 2*i))
		msgs = append(msgs, fmt.Sprintf(`{"id": "%s", "role": "assistant", "parts": [{"type": "text", "text": "Answer number %d. %s", "state": "done"}], "_parentId": "%s", "_depth": %d, "_metadata": {"model": "fake:fake-1"}, "_createdAt": "2026-11-27T09:00:%02d.000Z"}`, r, i, strings.Repeat(qsPad, 6), u, 2*i+1, 2*i+1))
		ids = append(ids, `"`+u+`"`, `"`+r+`"`)
		parent = `"` + r + `"`
	}
	long := `{"id": "ql-t", "title": "Long", "model": "fake:fake-1", "metadata": {"activePath": [` + strings.Join(ids, ",") + `]}, "createdAt": "2026-11-27T09:00:00.000Z", "updatedAt": "2026-11-27T09:00:20.000Z", "messages": [` + strings.Join(msgs, ",") + `]}`
	return `{"threads": [` + th + `, ` + long + `]}`
}

func TestE2EQuoteSelect(t *testing.T) {
	var cur ui.TextSelection
	var has bool
	a, p, tt := qsE2EStart(t, qsSeed(), func(c *ui.Context) { cur, has = c.TextSelection() })
	defer a.Close()
	a.openThread("qs-t")
	p.until(t, "thread", 10*time.Second, tt, func() bool {
		ts := a.states["qs-t"]
		return ts != nil && ts.data != nil && len(ts.data.Messages) == 2
	})
	tt.Move(640, 20)
	tt.Advance(700 * time.Millisecond)
	st := &a.msgChrome().sel
	reset := func() {
		tt.ClickAt(700, 600) // the list's empty space under the reply
		tt.Advance(300 * time.Millisecond)
		if st.open {
			t.Fatalf("a press elsewhere left the pill open")
		}
	}

	find := func(text string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(text)
		if !ok {
			t.Fatalf("%q not drawn: %q", text, tt.Texts())
		}
		return r
	}
	drag := func(text string) {
		t.Helper()
		r := find(text)
		y := r.Y + min(r.H/2, 9)
		tt.Press(r.X+1, y)
		for i := 1; i <= 6; i++ {
			tt.Move(r.X+1+(r.W-2)*float32(i)/6, y)
			tt.Advance(16 * time.Millisecond)
		}
		tt.Release(r.X+r.W-1, y)
		tt.Advance(300 * time.Millisecond)
	}
	clicks := func(n int, x, y float32) {
		for i := 0; i < n; i++ {
			if i > 0 {
				tt.Advance(40 * time.Millisecond)
			}
			tt.Press(x, y)
			tt.Release(x, y)
		}
		tt.Advance(300 * time.Millisecond)
	}
	dbl := func(x, y float32) { clicks(3, x, y) } // a triple click takes the line
	// The pill is by where the selection was let go, inside the window.
	checkPill := func(name string) {
		t.Helper()
		if !st.open || st.msgID == "" {
			t.Fatalf("%s: no pill (open=%v msg=%q text=%q)", name, st.open, st.msgID, st.text)
		}
		pill, ok := tt.Find("Quote") // the pill's first button
		if !ok {
			t.Fatalf("%s: the pill is not drawn", name)
		}
		if pill.X < 0 || pill.X+pill.W > 1280 || pill.Y < 0 || pill.Y+pill.H > 820 {
			t.Errorf("%s: pill %v outside the window", name, pill)
		}
		if d := pill.Y + pill.H - (st.ay - 10); d < -12 || d > 40+pill.H {
			t.Errorf("%s: pill %v far from where the selection was let go (%v,%v)", name, pill, st.ax, st.ay)
		}
	}

	// Every kind of block opens the pill, for the message it is in.
	for _, c := range []struct{ name, text string }{
		{"plain", "The quick brown fox jumps over the lazy dog near the river bank at dawn."},
		// The link's text: its URL is in the source, not on screen.
		{"link", "See ￼the selection docs before you change how quoting works."},
		{"cjk", "我发现对话里的选中回复批注能力经常失效，需要参考桌面端的方案修复。"},
		{"list", "Second list item with ￼inline_code()￼ and bold words"},
		{"code", "func main() {\n    fmt.Println(\"quote me\")\n}"},
		{"table", "alpha cell"},
	} {
		drag(c.text)
		checkPill(c.name)
		if st.msgID != "qs-a" {
			t.Errorf("%s: pill for %q, want qs-a", c.name, st.msgID)
		}
		if c.name == "plain" {
			shot(t, tt, "qs-1-select")
		}
		reset()
	}
	drag("How does the selection pill work in this window?")
	checkPill("user")
	if st.msgID != "qs-u" {
		t.Errorf("user: pill for %q", st.msgID)
	}
	reset()

	// A double click keeps the word, as everywhere on the platform
	// (X: @qsx08148863: it took the whole line).
	plain := find("The quick brown fox jumps over the lazy dog near the river bank at dawn.")
	clicks(2, plain.X+plain.W*0.3, plain.Y+9)
	if !has || len(cur.Parts) != 1 || cur.Parts[0].End-cur.Parts[0].Start > 8 || cur.Parts[0].End == cur.Parts[0].Start {
		t.Errorf("double click in prose: %v %+v, want one word", has, cur)
	}
	reset()

	// A triple click in a code block takes its line; in prose, the
	// paragraph (a CJK word is one rune, too short for the pill).
	code := find("func main() {\n    fmt.Println(\"quote me\")\n}")
	dbl(code.X+80, code.Y+code.H/2)
	checkPill("dblclick code")
	if st.text != `fmt.Println("quote me")` {
		t.Errorf("double click in code: %q, want the line", st.text)
	}
	shot(t, tt, "qs-2-double-click-line")
	reset()
	cjk := find("我发现对话里的选中回复批注能力经常失效，需要参考桌面端的方案修复。")
	dbl(cjk.X+40, cjk.Y+9)
	checkPill("dblclick cjk")
	if st.text != "我发现对话里的选中回复批注能力经常失效，需要参考桌面端的方案修复。" {
		t.Errorf("double click in prose: %q, want the paragraph", st.text)
	}

	// Escape dismisses it, and the selection stays.
	tt.Key(0, ui.KeyEscape)
	tt.Advance(200 * time.Millisecond)
	if st.open || !has {
		t.Errorf("Escape: open=%v selection=%v", st.open, has)
	}
	reset()

	// Quote puts the line in the composer as a reply's quote, caret there.
	dbl(code.X+80, code.Y+code.H/2)
	checkPill("dblclick code again")
	if err := tt.Click("Quote"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(500 * time.Millisecond)
	rt := a.n3aS().pending["qs-t"]
	if rt == nil || rt.cite == nil || rt.cite.Text != `fmt.Println("quote me")` || rt.MessageID != "qs-a" {
		t.Fatalf("quote: %+v", rt)
	}
	if a.n3aS().focusKey == "" {
		t.Errorf("the composer did not take the caret")
	}
	if st.open {
		t.Errorf("the pill stayed after Quote")
	}
	shot(t, tt, "qs-3-composer-quote")
	delete(a.n3aS().pending, "qs-t")

	// A long thread: the pill follows its selection as the list scrolls
	// and as a reply below it streams, rather than going for good.
	a.openThread("ql-t")
	p.until(t, "long", 10*time.Second, tt, func() bool {
		ts := a.states["ql-t"]
		return ts != nil && ts.data != nil && len(ts.data.Messages) == 16
	})
	tt.Move(640, 20)
	tt.Advance(900 * time.Millisecond)
	r := find("Answer number 7. " + strings.TrimSpace(strings.Repeat(qsPad, 6)))
	y := r.Y + 9
	tt.Press(r.X+1, y)
	tt.Move(r.X+r.W/2, y)
	tt.Move(r.X+200, y)
	tt.Release(r.X+200, y)
	tt.Advance(300 * time.Millisecond)
	checkPill("long")
	if st.msgID != "ql-a7" {
		t.Errorf("long: pill for %q", st.msgID)
	}
	ay := st.ay
	tt.Wheel(r.X+20, r.Y+40, 0, -60) // up: the list starts at its bottom
	tt.Advance(400 * time.Millisecond)
	if !st.open || !has || st.ay == ay {
		t.Errorf("scrolled: open=%v selection=%v anchor %v→%v", st.open, has, ay, st.ay)
	}
	if st.open && cur.Rect.Y+cur.Rect.H > 0 {
		checkPill("scrolled")
	}
	tt.Wheel(r.X+20, r.Y+40, 0, 60)
	tt.Advance(400 * time.Millisecond)
	if !st.open {
		t.Errorf("scrolled back: the pill went")
	}
	ts := a.states["ql-t"]
	m := &ts.data.Messages[len(ts.data.Messages)-1]
	for i := 0; i < 5; i++ {
		for j := range m.Message.Parts {
			if m.Message.Parts[j].Type == "text" {
				m.Message.Parts[j].Text += "\n\nMore streamed text arrives here, line " + fmt.Sprint(i) + "."
			}
		}
		tt.Advance(100 * time.Millisecond)
	}
	if !st.open || !has {
		t.Errorf("streamed: open=%v selection=%v", st.open, has)
	}
}

// qsE2EStart is msgE2EStart with after run on each frame after the view,
// to read what the frame's context holds (its text selection).
func qsE2EStart(t *testing.T, seed string, after func(c *ui.Context)) (*App, *pump, *ui.Tester) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	llm := msgScriptedLLM(t)
	ctx := context.Background()
	body, _ := json.Marshal(map[string]any{
		"id": "fake", "name": "Fake", "type": "custom", "apiKey": "x", "baseURL": llm,
		"enabled": true, "models": []string{"fake-1"}, "apiFormat": "openai-chat",
	})
	if resp, err := http.Post(base+"/api/providers", "application/json", bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	} else if resp.Body.Close(); resp.StatusCode >= 300 {
		req, _ := http.NewRequest(http.MethodPut, base+"/api/providers/fake", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if resp, err := http.DefaultClient.Do(req); err != nil {
			t.Fatal(err)
		} else {
			resp.Body.Close()
		}
	}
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
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(func(c *ui.Context) { a.View(c); after(c) }, 1280, 820)
	tt.SetScale(2)
	a.Connect(base)
	p.until(t, "connect", 20*time.Second, tt, func() bool {
		return a.connected && a.threadsReady && len(a.models) > 0 && a.defaultModel != ""
	})
	return a, p, tt
}

// TestE2EQuoteSelectFile: in the file preview a triple click takes the
// line, and its popup quotes it with the path and line.
func TestE2EQuoteSelectFile(t *testing.T) {
	e := artE2ESetup(t, false)
	a, tt := e.a, e.tt
	s := a.artS()
	e.wait(t, "workspace bound", func() bool { return a.artReady() })
	x, y := artRailButtonAt(0)
	tt.ClickAt(x, y)
	tt.Move(300, 500)
	e.idle(800 * time.Millisecond)
	e.wait(t, "tree", func() bool { return s.files.loaded && len(s.files.tree) > 0 })
	for _, i := range []int{1, 2} {
		x, y := artTreeRowAt(i)
		tt.ClickAt(x, y)
		tt.Move(300, 500)
		e.idle(300 * time.Millisecond)
	}
	e.wait(t, "main.ts", func() bool { v := &s.files.view; return v.path == "src/main.ts" && !v.loading })
	e.idle(800 * time.Millisecond)

	line, ok := tt.Find("    console.log(msg, bye(name));")
	if !ok {
		t.Fatalf("code line not found: %v", tt.Texts())
	}
	for i := 0; i < 3; i++ {
		tt.Press(line.X+60, line.Y+line.H/2)
		tt.Release(line.X+60, line.Y+line.H/2)
		e.idle(40 * time.Millisecond)
	}
	e.idle(400 * time.Millisecond)
	q := &a.tk.qPop
	if !q.open || q.start != 6 || q.end != 6 {
		t.Fatalf("triple click: open=%v lines %d-%d, want line 6", q.open, q.start, q.end)
	}
	if !strings.Contains(q.text, "console.log(msg, bye(name));") {
		t.Errorf("double click: %q", q.text)
	}
	if pop, ok := tt.Find("Quote selection"); !ok || pop.Y+pop.H > line.Y+4 && pop.Y < line.Y+line.H-4 {
		t.Errorf("popup %v over the line %v", pop, line)
	}
	shot(t, tt, "qs-4-file-double-click")
	tt.Key(0, ui.KeyEscape)
	e.idle(200 * time.Millisecond)
	if q.open {
		t.Errorf("Escape left the popup open")
	}
	for i := 0; i < 3; i++ {
		tt.Press(line.X+60, line.Y+line.H/2)
		tt.Release(line.X+60, line.Y+line.H/2)
		e.idle(40 * time.Millisecond)
	}
	e.idle(400 * time.Millisecond)
	if err := tt.Click("Quote selection"); err != nil {
		t.Fatal(err)
	}
	e.idle(600 * time.Millisecond)
	if qt := a.tk.quote; qt == nil || qt.filePath != "src/main.ts" || qt.start != 6 || qt.end != 6 {
		t.Fatalf("quote %+v", qt)
	}
	shot(t, tt, "qs-5-file-composer-quote")
}
