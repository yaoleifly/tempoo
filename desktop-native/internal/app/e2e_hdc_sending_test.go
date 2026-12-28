//go:build e2e

package app

// A new chat's first message shows the moment it's sent: the pane has no
// transcript yet, and the message stands where "No conversation yet"
// stood until the transcript has it (herdr/chat_sending.go).

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestE2EHdcSendingFirstMessage(t *testing.T) {
	for _, dark := range []bool{false, true} {
		hdcSendingCase(t, dark)
	}
}

func hdcSendingCase(t *testing.T, dark bool) {
	scheme := map[bool]string{false: "light", true: "dark"}[dark]
	var fx *hdcFixture
	hdcE2EFixture = func(f *hdcFixture) {
		fx = f
		f.Chats["p2"] = json.RawMessage(`{"error":{"code":"no_agent_session"}}`)
	}
	t.Cleanup(func() { hdcE2EFixture = nil })
	e := hdcE2ESetup(t, dark)
	e.cur = "p2"
	tt := e.tt
	tt.Frame()
	st := e.a.hdcSt()
	e.until(t, "no transcript yet", func() bool {
		return st.store != nil && st.store.State().Phase.Kind == "unavailable" && tt.HasText("Show terminal")
	})
	tt.Move(640, 5)
	e.idle(600 * time.Millisecond)
	shot(t, tt, "hdc-sending-empty-"+scheme)

	const msg = "Fix the flaky upload test"
	ps := st.panes["local:p2"]
	d := st.draft("local:p2")
	d.text = msg
	e.a.hdcSubmit(ps, d, func(string) {})
	tt.Frame()
	if !tt.HasText(msg) {
		t.Fatal("the message isn't shown the moment it's sent")
	}
	if tt.HasText("Show terminal") {
		t.Fatal("the no-transcript placeholder still shows over the message sent")
	}
	if d.text != "" {
		t.Fatalf("the box kept %q", d.text)
	}
	e.idle(600 * time.Millisecond)
	shot(t, tt, "hdc-sending-sent-"+scheme)

	// The agent writes its transcript: its row takes the place of the one
	// shown, and the message shows once.
	fx.Chats["p2"] = json.RawMessage(`{"page":{"start":0,"end":2,"items":[{"id":"u1","kind":"user","text":"` + msg + `","time":"2026-11-25T09:00:00Z"},{"id":"a1","kind":"assistant","text":"Looking at the upload test now.","time":"2026-11-25T09:00:05Z"}]},"queued":[],"settings":{"cwd":"/Users/me/alma"},"home":"/Users/me"}`)
	st.store.Nudge()
	e.until(t, "the transcript", func() bool {
		s := st.store.State()
		return len(s.Sending) == 0 && len(s.Items) == 2 && tt.HasText("Looking at the upload test now.")
	})
	n := 0
	for _, s := range tt.Texts() {
		if strings.Contains(s, msg) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("the message shows %d times", n)
	}
	tt.Move(640, 5)
	e.idle(600 * time.Millisecond)
	shot(t, tt, "hdc-sending-arrived-"+scheme)
}
