package app

import (
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Text selected in a dialog over the chat is the dialog's: the pill for a
// message's text stays away, though a message behind it is where the
// selection is and has the same words (Discord: Lifesign).
func TestSelectionInADialogOverTheChat(t *testing.T) {
	prev := aboutUpd
	t.Cleanup(func() { aboutUpd = prev })
	a, ts := liveApp()
	t.Cleanup(a.Close)
	for i := range 12 {
		a.handleEvent(ev("message_added", mustMsg("u"+strconv.Itoa(i), "user", "message "+strconv.Itoa(i)+" the same words", i)))
	}
	tt := ui.NewTester(a.View, 1200, 800)
	settle := func() {
		for range 40 {
			tt.Frame()
			tt.Advance(16e6)
		}
	}
	settle()
	drag := func(s string) {
		t.Helper()
		all := tt.FindAll(s)
		if len(all) == 0 {
			t.Fatalf("no %q in %q", s, tt.Texts())
		}
		r := all[len(all)-1]
		tt.Press(r.X+1, r.Y+r.H/2)
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		tt.Move(r.X+r.W-1, r.Y+r.H/2)
		tt.Release(r.X+r.W-1, r.Y+r.H/2)
		settle()
	}
	st := &a.msgChrome().sel
	last := "message 11 the same words"
	drag(last)
	if !st.open || st.msgID != "u11" || st.threadID != ts.id {
		t.Fatalf("a message's text: open %v, message %q", st.open, st.msgID)
	}
	tt.Key(0, ui.KeyEscape)
	settle()

	a.cvApp().updOpen = true
	aboutUpd = aboutUpdate{status: "update-downloaded", version: "1.1.0", pending: &pkgUpdate{Version: "1.1.0", Notes: "the same words"}}
	settle()
	drag("the same words")
	if st.evaluated == "" {
		t.Fatal("the dialog's text was not selected")
	}
	if st.open {
		t.Fatalf("the dialog's text opened the pill of message %q", st.msgID)
	}
}
