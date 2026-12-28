package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func TestY2UpstreamRetryCountdownAndLocales(t *testing.T) {
	base := time.UnixMilli(1_800_000_000_000)
	cur := base
	oldNow := y2RetryNow
	y2RetryNow = func() time.Time { return cur }
	t.Cleanup(func() {
		y2RetryNow = oldNow
		i18n.SetLanguage("en")
	})

	a := New()
	a.current = "t1"
	a.handleEvent(api.Event{Type: "thread_generating", Data: json.RawMessage(`{"id":"t1","isGenerating":true}`)})

	// HTTP 500 with 3s backoff and boilerplate message (should not duplicate "Internal Server Error").
	a.handleEvent(api.Event{
		Type: "generation_retry",
		Data: json.RawMessage(`{"threadId":"t1","attempt":2,"maxAttempts":3,"statusCode":500,"message":"Internal Server Error","retryInMs":3000}`),
	})
	i18n.SetLanguage("en")
	if got, _ := a.y2TypingLabel(); got != "Upstream error (500) · retrying in 3s (2/3)…" {
		t.Fatalf("en countdown 3s = %q", got)
	}
	i18n.SetLanguage("zh-CN")
	if got, _ := a.y2TypingLabel(); got != "上游返回 500，3 秒后重试（第 2/3 次）…" {
		t.Fatalf("zh countdown 3s = %q", got)
	}
	i18n.SetLanguage("ja")
	if got, _ := a.y2TypingLabel(); got != "上流エラー (500) · 3秒後に再試行 (2/3)…" {
		t.Fatalf("ja countdown 3s = %q", got)
	}
	i18n.SetLanguage("ru")
	if got, _ := a.y2TypingLabel(); got != "Ошибка сервера (500) · повтор через 3с (2/3)…" {
		t.Fatalf("ru countdown 3s = %q", got)
	}

	// Advance 2.1s -> 1s left; advance past 3s -> active retrying state.
	cur = base.Add(2100 * time.Millisecond)
	i18n.SetLanguage("en")
	if got, _ := a.y2TypingLabel(); got != "Upstream error (500) · retrying in 1s (2/3)…" {
		t.Fatalf("en countdown 1s = %q", got)
	}
	cur = base.Add(3000 * time.Millisecond)
	if got, _ := a.y2TypingLabel(); got != "Upstream error (500) · retrying (2/3)…" {
		t.Fatalf("en in-flight = %q", got)
	}
	i18n.SetLanguage("zh-CN")
	if got, _ := a.y2TypingLabel(); got != "上游返回 500，正在第 2/3 次重试…" {
		t.Fatalf("zh in-flight = %q", got)
	}

	// HTTP 499 with informative upstream detail appends concise detail.
	i18n.SetLanguage("en")
	cur = base
	a.handleEvent(api.Event{
		Type: "generation_retry",
		Data: json.RawMessage(`{"threadId":"t1","attempt":2,"maxAttempts":3,"statusCode":499,"message":"upstream gateway closed","retryInMs":2000}`),
	})
	if got, _ := a.y2TypingLabel(); got != "Upstream error (499) · retrying in 2s (2/3)… · upstream gateway closed" {
		t.Fatalf("en 499 detail = %q", got)
	}

	// Network error without status code shows reason directly.
	a.handleEvent(api.Event{
		Type: "generation_retry",
		Data: json.RawMessage(`{"threadId":"t1","attempt":3,"maxAttempts":6,"message":"Connection reset","retryInMs":4000}`),
	})
	if got, _ := a.y2TypingLabel(); got != "Connection reset · retrying in 4s (3/6)…" {
		t.Fatalf("en network reason = %q", got)
	}
	// Very long detail is truncated to 1 line cleanly.
	longMsg := strings.Repeat("upstream-busy-", 10)
	a.handleEvent(api.Event{
		Type: "generation_retry",
		Data: json.RawMessage(`{"threadId":"t1","attempt":2,"maxAttempts":3,"statusCode":502,"message":"` + longMsg + `","retryInMs":2000}`),
	})
	got, _ := a.y2TypingLabel()
	if !strings.HasPrefix(got, "Upstream error (502) · retrying in 2s (2/3)… · ") || !strings.HasSuffix(got, "…") {
		t.Fatalf("truncated detail = %q", got)
	}
}

// A turn that moves on to a backup model says which one, and why.
func TestY2UpstreamRetrySwitchesModel(t *testing.T) {
	t.Cleanup(func() { i18n.SetLanguage("en") })
	a := New()
	a.current = "t1"
	a.handleEvent(api.Event{Type: "thread_generating", Data: json.RawMessage(`{"id":"t1","isGenerating":true}`)})
	for _, c := range []struct{ lang, data, want string }{
		{"en", `"statusCode":429,"message":"You exceeded your quota","model":"p1:gpt-5.2:high"`, "You exceeded your quota · switching to gpt-5.2:high…"},
		{"zh-CN", `"statusCode":429,"message":"You exceeded your quota","model":"p1:gpt-5.2:high"`, "You exceeded your quota，换用 gpt-5.2:high…"},
		{"en", `"statusCode":503,"message":"Service Unavailable","model":"p1:m"`, "HTTP 503 · switching to m…"},
		{"en", `"model":"p1:m"`, "Upstream error · switching to m…"},
	} {
		i18n.SetLanguage(c.lang)
		a.handleEvent(api.Event{Type: "generation_retry", Data: json.RawMessage(`{"threadId":"t1","attempt":1,"maxAttempts":1,"retryInMs":200,` + c.data + `}`)})
		if got, _ := a.y2TypingLabel(); got != c.want {
			t.Errorf("%s: %q, want %q", c.lang, got, c.want)
		}
	}
	// The backup model starting keeps the notice; its first words end it.
	i18n.SetLanguage("en")
	a.handleEvent(api.Event{Type: "thread_generating", Data: json.RawMessage(`{"id":"t1","isGenerating":true,"model":"p1:m"}`)})
	if r := a.y2RetryFor("t1"); r == nil || r.model != "p1:m" {
		t.Fatalf("the notice went when the backup model started: %+v", r)
	}
	a.handleEvent(api.Event{Type: "message_delta", Data: json.RawMessage(`{"threadId":"t1","messageId":"m1","deltas":[]}`)})
	if r := a.y2RetryFor("t1"); r != nil {
		t.Fatalf("still there after the first words: %+v", r)
	}
	// A turn on any other model is a new one, and so is an ordinary retry's.
	for _, data := range []string{`"model":"p1:m"`, `"statusCode":500`} {
		a.handleEvent(api.Event{Type: "generation_retry", Data: json.RawMessage(`{"threadId":"t1","attempt":1,"maxAttempts":1,` + data + `}`)})
		a.handleEvent(api.Event{Type: "thread_generating", Data: json.RawMessage(`{"id":"t1","isGenerating":true,"model":"p1:other"}`)})
		if r := a.y2RetryFor("t1"); r != nil {
			t.Fatalf("%s: left over in a new turn: %+v", data, r)
		}
	}
}

func TestY2UpstreamRetryClearingAndThreadSwitch(t *testing.T) {
	i18n.SetLanguage("en")
	a := New()
	a.current = "t1"
	setRetry := func(tid string) {
		a.handleEvent(api.Event{
			Type: "generation_retry",
			Data: json.RawMessage(`{"threadId":"` + tid + `","attempt":2,"maxAttempts":3,"statusCode":500,"retryInMs":2000}`),
		})
	}

	// Switching away and back preserves the active retry status on t1.
	setRetry("t1")
	a.current = "t2"
	if got, _ := a.y2TypingLabel(); got != "Thinking..." {
		t.Fatalf("t2 leaked t1 retry: %q", got)
	}
	a.current = "t1"
	if a.y2RetryFor("t1") == nil {
		t.Fatal("t1 retry lost on thread switch")
	}

	// First streaming delta clears immediately.
	a.handleEvent(api.Event{Type: "message_delta", Data: json.RawMessage(`{"threadId":"t1","messageId":"m1","deltas":[{"type":"text_append","partIndex":0,"text":"hi"}]}`)})
	if a.y2RetryFor("t1") != nil {
		t.Fatal("message_delta did not clear retry status")
	}

	// Assistant message_added with empty shell does NOT clear, while real content clears immediately.
	setRetry("t1")
	a.handleEvent(api.Event{Type: "message_added", Data: json.RawMessage(`{"id":"m2","threadId":"t1","message":{"role":"assistant","parts":[]}}`)})
	if a.y2RetryFor("t1") == nil {
		t.Fatal("empty assistant shell should not clear retry status")
	}
	a.handleEvent(api.Event{Type: "message_added", Data: json.RawMessage(`{"id":"m3","threadId":"t1","message":{"role":"assistant","parts":[{"type":"text","text":"hello"}]}}`)})
	if a.y2RetryFor("t1") != nil {
		t.Fatal("non-empty assistant message_added did not clear retry status")
	}

	// Explicit clear frame clears immediately.
	setRetry("t1")
	a.handleEvent(api.Event{Type: "generation_retry", Data: json.RawMessage(`{"threadId":"t1","clear":true}`)})
	if a.y2RetryFor("t1") != nil {
		t.Fatal("explicit clear frame did not clear retry status")
	}

	// Reset broadcast does NOT clear, while real thread_generating:false does (postmortem/012).
	setRetry("t1")
	a.handleEvent(api.Event{Type: "thread_generating", Data: json.RawMessage(`{"id":"t1","isGenerating":false,"reason":"reset"}`)})
	if a.y2RetryFor("t1") == nil {
		t.Fatal("reset sync should not clear retry status")
	}
	a.handleEvent(api.Event{Type: "thread_generating", Data: json.RawMessage(`{"id":"t1","isGenerating":false}`)})
	if a.y2RetryFor("t1") != nil {
		t.Fatal("real turn end did not clear retry status")
	}

	// generation_error and generating_snapshot without thread clear it.
	setRetry("t1")
	a.handleEvent(api.Event{Type: "generation_error", Data: json.RawMessage(`{"threadId":"t1","error":"failed"}`)})
	if a.y2RetryFor("t1") != nil {
		t.Fatal("generation_error did not clear retry status")
	}
	setRetry("t1")
	a.handleEvent(api.Event{Type: "generating_snapshot", Data: json.RawMessage(`{"ids":["other"]}`)})
	if a.y2RetryFor("t1") != nil {
		t.Fatal("generating_snapshot without t1 did not clear retry status")
	}
}
