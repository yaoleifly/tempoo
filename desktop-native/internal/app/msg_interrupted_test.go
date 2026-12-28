package app

import (
	"strings"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// miState is a thread that ends with m.
func miState(m api.Message) *threadState {
	return &threadState{id: "t1", data: &api.ThreadWithMessages{Messages: []api.Message{m}}}
}

func TestMsgInterruptedPersistsWithPartialReply(t *testing.T) {
	t.Cleanup(func() { i18n.SetLanguage("en") })
	for _, lang := range []string{"en", "zh-CN", "ja", "ru"} {
		i18n.SetLanguage(lang)
		m := makeMsg(t, "partial", []api.Part{{Type: "text", Text: "partial reply"}}, map[string]any{"turnEndReason": "error"})
		if text := msgInterruptedText(miState(m), &m, false); text == "" || (lang == "zh-CN" && !strings.Contains(text, "回复已中断")) {
			t.Fatalf("%s: missing interruption notice: %q", lang, text)
		}
		if m.Message.Parts[0].Text != "partial reply" {
			t.Fatal("notice changed the saved answer")
		}
	}
}

func TestMsgInterruptedDoesNotLabelStopsSuccessfulOrStreamingReplies(t *testing.T) {
	for _, tc := range []struct {
		reason                   string
		stopped, streaming, user bool
	}{
		{reason: "stop"}, {reason: "length"}, {}, {reason: "error", stopped: true}, {reason: "error", streaming: true}, {reason: "error", user: true},
	} {
		m := makeMsg(t, "m", nil, map[string]any{"turnEndReason": tc.reason, "stopped": tc.stopped})
		if tc.user {
			m.Message.Role = "user"
		}
		if got := msgInterruptedText(miState(m), &m, tc.streaming); got != "" {
			t.Errorf("%+v: unwanted interruption: %s", tc, got)
		}
	}
}

// The notice says something new, or nothing: not beside the error card, not
// under a row that is itself the error, not on a reply the chat went on from.
func TestMsgInterruptedSaysItOnce(t *testing.T) {
	bad := map[string]any{"turnEndReason": "error"}
	m := makeMsg(t, "partial", nil, bad)
	if msgInterruptedText(miState(m), &m, false) == "" {
		t.Fatal("no notice on the last reply")
	}
	card := miState(m)
	card.lastError = "ACP connection closed"
	if got := msgInterruptedText(card, &m, false); got != "" {
		t.Errorf("beside the error card: %q", got)
	}
	on := miState(m)
	on.data.Messages = append(on.data.Messages, makeMsg(t, "next", nil, nil))
	if got := msgInterruptedText(on, &m, false); got != "" {
		t.Errorf("on an answered reply: %q", got)
	}
	g := makeMsg(t, "genfail-1766", nil, bad)
	if got := msgInterruptedText(miState(g), &g, false); got != "" {
		t.Errorf("under a genfail row: %q", got)
	}
}
