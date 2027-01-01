package app

import (
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// TestUx31ApprovalNotify: a call held for approval in a thread not on
// screen raises one sticky card naming the thread, with Allow and Deny;
// it goes when the approval is no longer pending, and an approval already
// known (the connect-time baseline) raises nothing.
func TestUx31ApprovalNotify(t *testing.T) {
	chime, speak, use := qwNtChime, qwNtSpeak, hdnUseSystem
	qwNtChime, qwNtSpeak = func() {}, func(*App, string) {}
	hdnUseSystem = func() bool { return false }
	qwNt, ux31Cards = qwNtManager{}, map[string]string{}
	t.Cleanup(func() {
		qwNtChime, qwNtSpeak, hdnUseSystem = chime, speak, use
		qwNt, ux31Cards = qwNtManager{}, map[string]string{}
	})
	a := New()
	a.threads = []api.Thread{{ID: "t1", Title: "Fix the build"}}
	s := a.msgPending()
	r := api.ApprovalRequest{RequestID: "r1", ThreadID: "t1", Title: "Allow Bash Command?"}
	a.ux31ApprovalShown(s, r)
	a.ux31ApprovalShown(s, r)
	all := append(append([]*qwNtItem{}, qwNt.visible...), qwNt.queue...)
	if len(all) != 1 {
		t.Fatalf("%d cards", len(all))
	}
	n := all[0].n
	if n.Title != "Fix the build" || n.Message != "Allow Bash Command?" || !n.Sticky || len(n.Actions) != 2 || n.Actions[0].ID != "allow" {
		t.Fatalf("card %+v", n)
	}
	s.approvals = []api.ApprovalRequest{r}
	a.ux31Settle(s)
	if len(qwNt.visible)+len(qwNt.queue) != 1 {
		t.Fatal("card went while still pending")
	}
	s.approvals = nil
	a.ux31Settle(s)
	if len(qwNt.visible)+len(qwNt.queue) != 0 || len(ux31Cards) != 0 {
		t.Fatalf("card stayed after the approval was decided")
	}
	// Known already: no card.
	s.approvals = []api.ApprovalRequest{{RequestID: "r2", ThreadID: "t1"}}
	a.ux31ApprovalShown(s, s.approvals[0])
	if len(qwNt.visible)+len(qwNt.queue) != 0 {
		t.Fatal("baseline approval notified")
	}
}

// TestUx31QuestionNotify: a question raises a card with its text, and the
// card goes when the question is no longer pending.
func TestUx31QuestionNotify(t *testing.T) {
	chime, speak, use := qwNtChime, qwNtSpeak, hdnUseSystem
	qwNtChime, qwNtSpeak = func() {}, func(*App, string) {}
	hdnUseSystem = func() bool { return false }
	qwNt, ux31Cards = qwNtManager{}, map[string]string{}
	t.Cleanup(func() {
		qwNtChime, qwNtSpeak, hdnUseSystem = chime, speak, use
		qwNt, ux31Cards = qwNtManager{}, map[string]string{}
	})
	a := New()
	s := a.msgPending()
	q := api.QuestionRequest{RequestID: "q1", ThreadID: "t9", Questions: []api.Question{{Question: "Which  chart\nlibrary?"}}}
	a.ux31QuestionShown(s, q)
	it := qwNtTop()
	if it == nil || it.n.Title != "Alma" || it.n.Message != "Which chart library?" || !it.n.Sticky {
		t.Fatalf("card %+v", it)
	}
	a.ux31Settle(s)
	if len(qwNt.visible)+len(qwNt.queue) != 0 {
		t.Fatal("card stayed after the question was answered")
	}
}

// Alma's main conversation speaks in her name, whatever its own title is; any
// other conversation keeps its title (X: @T_t__biu).
func TestMainConversationNotifyTitle(t *testing.T) {
	a := New()
	a.threads = []api.Thread{{ID: "main", Title: "Trip to Kyoto"}, {ID: "t1", Title: "Fix the build"}}
	a.sb.pers.id = "main"
	want := func(id, title string) {
		t.Helper()
		if got := a.ux31ThreadTitle(id); got != title {
			t.Errorf("%q is titled %q, want %q", id, got, title)
		}
	}
	want("main", "Alma")
	a.bots.bots = []api.BotProfile{{ID: "b2", Name: "Rex"}, {ID: "alma", Name: "Mia", IsDefault: true}}
	want("main", "Mia")
	want("t1", "Fix the build")
	want("", "Alma")
	// Known only by the bot, before the sidebar has read which one it is.
	id := "main"
	a.sb.pers.id, a.bots.bots[1].DmThreadID = "", &id
	want("main", "Mia")
	want("t1", "Fix the build")
}
