package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/ledger"
)

// A silent turn says how long it has been and what the model has to read,
// and only once it has been silent for a while.
func TestY2WaitText(t *testing.T) {
	t.Cleanup(func() { i18n.SetLanguage("en") })
	u := &api.ContextUsage{TotalTokens: 25211}
	i18n.SetLanguage("en")
	for _, tc := range []struct {
		d    time.Duration
		u    *api.ContextUsage
		want string
	}{
		{0, u, ""},
		{y2WaitQuiet - time.Millisecond, u, ""},
		{y2WaitQuiet, u, "10s · ~25.2K tokens of context"},
		{95 * time.Second, u, "1m 35s · ~25.2K tokens of context"},
		{95 * time.Second, nil, "1m 35s"},
		{95 * time.Second, &api.ContextUsage{}, "1m 35s"},
	} {
		if got := y2WaitText(tc.d, tc.u); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.d, got, tc.want)
		}
	}
	for lang, want := range map[string]string{
		"zh-CN": "45s · 上下文约 25.2K tokens", "ja": "45s · コンテキスト約 25.2K トークン", "ru": "45s · контекст ~25.2K токенов",
		"ko": "45s · 컨텍스트 토큰 약 25.2K개",
	} {
		i18n.SetLanguage(lang)
		if got := y2WaitText(45*time.Second, u); got != want {
			t.Errorf("%s: %q, want %q", lang, got, want)
		}
	}
}

// The note is on the typing row of a turn whose start is known, and gone
// with the first words of the reply, on a retry's countdown and on a
// compaction.
func TestY2WaitNote(t *testing.T) {
	i18n.SetLanguage("en")
	const id = "wait-note"
	t.Cleanup(func() { delete(ux50Since, id) })
	a, _ := liveApp()
	a.current = id
	msg := func(mid, role string) api.Message {
		return api.Message{ID: mid, ThreadID: id, Message: api.UIMessage{ID: mid, Role: role, Parts: []api.Part{{Type: "text", Text: "hi"}}}}
	}
	msgs := []api.Message{msg("u", "user")}
	ts := &threadState{id: id, data: &api.ThreadWithMessages{Thread: api.Thread{ID: id}, Messages: msgs}}
	a.states[id] = ts
	a.ctxUsage[id] = &api.ContextUsage{TotalTokens: 25211, ContextWindow: 40960}
	a.handleEvent(ev("thread_generating", map[string]any{"id": id, "isGenerating": true}))
	tt := ui.NewTester(func(c *ui.Context) {
		a.y2TypingFooter(c, a.palette(c), ts, msgs, a.generating[id])
	}, 700, 60)
	note := func() string {
		tt.Frame()
		for _, s := range tt.Texts() {
			if strings.Contains(s, "tokens of context") {
				return s
			}
		}
		return ""
	}
	if got := note(); got != "" {
		t.Fatalf("a turn just begun: %q", got)
	}
	ux50Since[id] = time.Now().Add(-95 * time.Second)
	tt.Advance(time.Second)
	if got := note(); !strings.HasPrefix(got, "1m 35s · ~25.2K") {
		t.Fatalf("after 95 s: %q in %q", got, tt.Texts())
	}
	a.cv.compacting = true
	if got := note(); got != "" {
		t.Fatalf("while compacting: %q", got)
	}
	a.cv.compacting = false
	msgs = append(msgs, msg("r", "assistant"))
	if got := note(); got != "" {
		t.Fatalf("once the reply began: %q", got)
	}
	msgs = msgs[:1]
	delete(ux50Since, id)
	if got := note(); got != "" {
		t.Fatalf("without a known start: %q", got)
	}
}

// A turn sent from this window has a start: the window marks it generating
// before the server's echo, which then finds nothing to begin. A send that
// never left takes its start back.
func TestY2WaitSendKeepsStart(t *testing.T) {
	for _, tc := range []struct {
		name string
		send func(a *App)
	}{
		{"composer", func(a *App) { a.cmpSend("th1", "generate_response", "hello", nil, nil) }},
		{"thread", func(a *App) { a.sendTo("th1", "hello") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, _ := sendNoDupSetup(t)
			a.states["th1"].ledger = ledger.New()
			delete(ux50Since, "th1")
			t.Cleanup(func() { delete(ux50Since, "th1") })
			before := time.Now()
			tc.send(a)
			since, ok := ux50Since["th1"]
			if !ok || since.Before(before) {
				t.Fatalf("start = %v, %v; want one from the send on", since, ok)
			}
		})
	}
	t.Run("never left", func(t *testing.T) {
		a := New()
		done := make(chan func(), 8)
		a.post = func(f func()) { done <- f }
		a.socket = &api.Socket{} // not connected: the write fails
		a.states["th1"] = &threadState{id: "th1", ledger: ledger.New(), data: &api.ThreadWithMessages{}}
		delete(ux50Since, "th1")
		a.sendTo("th1", "hello")
		for deadline := time.After(5 * time.Second); a.generating["th1"]; {
			select {
			case f := <-done:
				f()
			case <-deadline:
				t.Fatal("the failed send never came back")
			}
		}
		if _, ok := ux50Since["th1"]; ok {
			t.Fatal("a send that never left kept its start")
		}
	})
}
