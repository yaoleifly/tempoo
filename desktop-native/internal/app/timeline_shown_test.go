package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// The turns at the right edge show from the second question, which is the
// chat's third message, in Alma's own chats and in an agent's alike. They
// used to wait for a sixth message (X: @LockUrLep).
func TestTimelineShownFromTheSecondQuestion(t *testing.T) {
	for _, tc := range []struct {
		roles string // u: a question, a: a reply, s: a system row
		want  bool
	}{
		{"", false},
		{"u", false},
		{"ua", false},
		{"uaa", false}, // one question, answered in two parts: nowhere to jump to
		{"us", false},
		{"uau", true},
		{"uaua", true},
		{"uaaaa", false},
		{"uaaaaa", true}, // as before: past five messages
	} {
		ts := &threadState{id: "t", data: &api.ThreadWithMessages{}}
		var items []herdr.ChatItem
		for i, r := range tc.roles {
			role, kind := "user", herdr.KindUser
			switch r {
			case 'a':
				role, kind = "assistant", herdr.KindAssistant
			case 's':
				role, kind = "system", herdr.KindTool
			}
			ts.data.Messages = append(ts.data.Messages, botIMMsgAt(t, string(rune('a'+i)), role, time.Unix(int64(i), 0), map[string]any{"type": "text", "text": "x"}))
			items = append(items, herdr.ChatItem{ID: string(rune('a' + i)), Kind: kind})
		}
		if got := t2TimelineShown(ts); got != tc.want {
			t.Errorf("own chat %q: %v, want %v", tc.roles, got, tc.want)
		}
		if got := hdcTlShown(items); got != tc.want {
			t.Errorf("agent chat %q: %v, want %v", tc.roles, got, tc.want)
		}
	}
	// A question still waiting to be sent isn't in the chat yet.
	if hdcTlShown([]herdr.ChatItem{{Kind: herdr.KindUser}, {Kind: herdr.KindAssistant}, {Kind: herdr.KindUser, Queued: true}}) {
		t.Error("a queued question counts")
	}
}

// A chat of three messages draws the marks, and keeps room for them.
func TestTimelineInAThreeMessageChat(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	a, ts := liveApp()
	t.Cleanup(a.Close)
	a.sidebarShown = true
	at := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	long := strings.TrimSpace(strings.Repeat("A line of the answer.\n\n", 30))
	msg := func(id, role, text string) api.Message {
		at = at.Add(time.Minute)
		return botIMMsgAt(t, id, role, at, map[string]any{"type": "text", "text": text})
	}
	ts.data.Messages = []api.Message{msg("u1", "user", "The first question"), msg("a1", "assistant", long)}
	tt := ui.NewTester(a.View, 1280, 800)
	pump := func() {
		for range 8 {
			tt.Frame()
			tt.Advance(60 * time.Millisecond)
		}
		tt.Frame()
	}
	pump()
	mdShot(t, tt, "timeline-2")
	if n := len(a.cv.tl.turns); a.cv.tl.thread == ts.id && n > 0 {
		t.Errorf("one question already has %d marks", n)
	}
	ts.data.Messages = append(ts.data.Messages, msg("u2", "user", "The second question"))
	pump()
	mdShot(t, tt, "timeline-3")
	if a.cv.tl.thread != ts.id || len(a.cv.tl.turns) != 2 {
		t.Fatalf("two questions, turns %d of %q", len(a.cv.tl.turns), a.cv.tl.thread)
	}
}
