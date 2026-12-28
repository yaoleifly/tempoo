package app

import (
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// The bar over the composer counts from the message that set the agent to
// work, though the transcript has only the one before.
func TestHdcSendMotionAsked(t *testing.T) {
	now := time.Now()
	last := now.Add(-5 * time.Minute)
	st := &herdr.ChatState{Sending: []herdr.ChatItem{{ID: "sending-1", Kind: herdr.KindUser, Text: "Move it up a line", Time: now}}}
	var m hdcSendMotion
	m.note(st, false, now)
	m.note(st, true, now.Add(time.Second))
	if got := m.asked(st, last); !got.Equal(now) {
		t.Fatalf("the turn was asked for at %v, want %v", got, now)
	}
	// One sent to it at work doesn't start the count again.
	st.Sending = append(st.Sending, herdr.ChatItem{ID: "sending-2", Kind: herdr.KindUser, Text: "Then the release notes", Time: now.Add(2 * time.Second)})
	m.note(st, true, now.Add(2*time.Second))
	if got := m.asked(st, last); !got.Equal(now) {
		t.Fatalf("a message sent to an agent at work started the count again: %v", got)
	}
	// The transcript has it.
	st.Sending = nil
	m.note(st, true, now.Add(3*time.Second))
	if got := m.asked(st, now); !got.Equal(now) {
		t.Fatalf("got %v, want the transcript's %v", got, now)
	}
}
