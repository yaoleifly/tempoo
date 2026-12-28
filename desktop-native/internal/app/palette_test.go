package app

import (
	"reflect"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestPalMatch(t *testing.T) {
	cases := []struct {
		value    string
		keywords []string
		search   string
		want     bool
	}{
		{"action:new-chat", []string{"new", "chat"}, "", true},
		{"action:new-chat", []string{"new", "chat"}, "NEW ch", true},
		{"action:new-chat", []string{"new", "chat"}, "new gallery", false},
		{"thread:abc", nil, "anything", true},
		{"file:x", nil, "anything", true},
		{"recent:Say hi", nil, "say", true},
	}
	for _, c := range cases {
		if got := palMatch(c.value, c.keywords, c.search); got != c.want {
			t.Errorf("palMatch(%q, %v, %q) = %v", c.value, c.keywords, c.search, got)
		}
	}
}

func TestNestedUpdate(t *testing.T) {
	tree := map[string]any{"chat": map[string]any{"a": 1.0, "soundEffects": map[string]any{"enabled": false, "volume": 0.5}}}
	got := nestedUpdate(tree, []string{"chat", "soundEffects", "enabled"}, true)
	want := map[string]any{"chat": map[string]any{"a": 1.0, "soundEffects": map[string]any{"enabled": true, "volume": 0.5}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("nestedUpdate = %v, want %v", got, want)
	}
}

func TestSettingDefaults(t *testing.T) {
	a := &App{settingsTree: map[string]any{"chat": map[string]any{"streamResponse": false}}}
	if v := a.settingAt("general.theme"); v != "system" {
		t.Errorf("unset theme = %v, want the renderer's default", v)
	}
	if v := a.settingAt("chat.streamResponse"); v != false {
		t.Errorf("stored false read as %v", v)
	}
}

func TestBuildSnippet(t *testing.T) {
	msg := func(s string) api.Message {
		var m api.Message
		m.Message.Parts = append(m.Message.Parts, api.Part{Type: "text", Text: s})
		return m
	}
	long := "0123456789012345678901234567890123456789012345678901234567890123456789 needle 0123456789012345678901234567890123456789012345678901234567890123456789"
	r := &api.ThreadSearchResult{Messages: []api.Message{msg("nothing here"), msg(long)}}
	r.Messages[1].ID = "m1"
	snippet, id, said := palFound(r, "NEEDLE")
	if id != "m1" || !said {
		t.Errorf("found in %q, said %v", id, said)
	}
	got := []rune(snippet)
	if got[0] != '…' || got[len(got)-1] != '…' || len(got) != 2+40+6+40 {
		t.Errorf("snippet %q", string(got))
	}
	r = &api.ThreadSearchResult{Messages: []api.Message{msg("first message")}}
	if s, id, _ := palFound(r, "zzz"); s != "first message" || id != "" {
		t.Errorf("a title match shows %q from %q", s, id)
	}
	// The words stand apart in the message: the server's best match.
	r = &api.ThreadSearchResult{Messages: []api.Message{msg("before"), msg("the deploy of last night")},
		Hits: []api.ThreadSearchHit{{MessageID: "gone", Snippet: "x"}, {MessageID: "u7", Snippet: "the deploy of last night"}}}
	r.Messages[0].ID, r.Messages[1].ID, r.Messages[1].Message.ID = "t1--u6", "t1--u7", "u7"
	if s, id, said := palFound(r, "night deploy"); s != "the deploy of last night" || id != "t1--u7" || said {
		t.Errorf("a match of words apart shows %q from %q, said %v", s, id, said)
	}
}
