//go:build e2e

package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// qwNtE2EReset puts the shared panel state back and silences the chime
// and speech.
func qwNtE2EReset(t *testing.T) {
	chime, speak := qwNtChime, qwNtSpeak
	qwNtChime = func() {}
	qwNtSpeak = func(*App, string) {}
	qwNt = qwNtManager{}
	t.Cleanup(func() {
		qwNtChime, qwNtSpeak = chime, speak
		qwNt = qwNtManager{}
	})
}

// qwNtE2EBackdrop shows the transparent panel over a desktop-like fill.
func qwNtE2EBackdrop(a *App) func(c *ui.Context) {
	return func(c *ui.Context) {
		p := a.palette(c)
		bg := ui.Hex("#c9ced6")
		if p.Dark {
			bg = ui.Hex("#2b2f36")
		}
		ui.Box(c).Fill().Background(bg).Children(func() { a.qwNtPanelView(c) })
	}
}

// TestE2EQwNtPanel: the notification card entering, settled, hovered with
// a queue (✕ and Clear all), its actions, swiped away; light and dark.
func TestE2EQwNtPanel(t *testing.T) {
	qwNtE2EReset(t)
	// One card at a time (the fallback panel); the macOS stack is
	// TestE2EC2NtStack.
	maxVis := qwNtMaxVisible
	qwNtMaxVisible = 1
	t.Cleanup(func() { qwNtMaxVisible = maxVis })
	a := New()
	tt := ui.NewTester(qwNtE2EBackdrop(a), qwNtPanelW, qwNtPanelH)
	tt.SetScale(2)
	for _, scheme := range []string{"light", "dark"} {
		qwNt = qwNtManager{}
		tt.SetDark(scheme == "dark")
		tt.Move(2, 300)
		a.qwNtTest()
		if it := qwNtTop(); it != nil { // m2: autoDismissMs: false, as the reference
			it.life, it.left = 0, 0
		}
		a.qwNtNotify(qwNtNotification{Title: "Inbox", Message: "2 new emails, latest from Ada", CTA: "View in Settings"})
		tt.Frame()
		tt.Advance(60 * time.Millisecond)
		shot(t, tt, scheme+"-nt-enter")
		tt.Advance(600 * time.Millisecond)
		shot(t, tt, scheme+"-nt-settled")
		if !tt.HasText("Hello from Alma") || !tt.HasText("Click for more") {
			t.Fatalf("card text missing: %v", tt.Texts())
		}
		// Hover the card: the timer pauses and ✕ / Clear all show.
		tt.Move(200, 50)
		tt.Advance(500 * time.Millisecond)
		shot(t, tt, scheme+"-nt-hover")
		if !tt.HasText("Clear all") {
			t.Errorf("Clear all missing with a queue: %v", tt.Texts())
		}
		left := qwNtTop().left
		tt.Advance(2 * time.Second)
		if qwNtTop().left != left {
			t.Errorf("timer ran while hovered: %v → %v", left, qwNtTop().left)
		}
		// Hover the destructive action.
		if r, ok := tt.Find("Dismiss"); ok {
			tt.Move(r.X+r.W/2, r.Y+r.H/2)
			tt.Advance(300 * time.Millisecond)
			shot(t, tt, scheme+"-nt-hover-action")
		} else {
			t.Error("Dismiss action missing")
		}
		// OK dismisses; the queued mail card follows.
		acted := ""
		qwNtTop().n.OnAction = func(id string) { acted = id }
		if r, ok := tt.Find("OK"); ok {
			tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		}
		tt.Move(2, 300)
		tt.Advance(100 * time.Millisecond)
		shot(t, tt, scheme+"-nt-exit")
		tt.Advance(time.Second)
		if acted != "ok" {
			t.Errorf("OK action = %q", acted)
		}
		if qwNtTop() == nil || qwNtTop().n.Title != "Inbox" {
			t.Fatalf("queued card not shown: %+v", qwNtTop())
		}
		tt.Advance(1500 * time.Millisecond)
		// m2: the bar where the reference shot has it (211/360 wide).
		qwNtTop().left = qwNtTop().life * 586 / 1000
		tt.Frame()
		shot(t, tt, scheme+"-nt-progress")
		// Hovered, the timer pauses.
		tt.Move(200, 50)
		tt.Advance(100 * time.Millisecond)
		left = qwNtTop().left
		tt.Advance(time.Second)
		if qwNtTop().left != left {
			t.Errorf("timer ran while hovered: %v → %v", left, qwNtTop().left)
		}
		tt.Move(2, 300)
		tt.Advance(5 * time.Second)
		tt.Advance(time.Second)
		if qwNtTop() != nil {
			t.Errorf("auto-dismiss did not run")
		}
	}
}

// TestE2EQwNtReply: a reply finishing while the window is not focused
// raises the notification with the first paragraph of the reply.
func TestE2EQwNtReply(t *testing.T) {
	qwNtE2EReset(t)
	base := qwE2ESeed(t)
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.View, 1200, 800)
	a.Connect(base)
	defer a.Close()
	p.until(t, "connect", 20*time.Second, tt, func() bool { return a.connected && len(a.models) > 0 && a.defaultModel != "" })
	a.send("Say hi")
	qwE2EWaitReply(t, a, p, tt)
	p.until(t, "notification", 10*time.Second, tt, func() bool { return qwNtTop() != nil })
	n := qwNtTop().n
	if !strings.HasPrefix(n.Message, "Hello from **native** Alma.") || strings.Contains(n.Message, "one") || n.CTA != "Open conversation" {
		t.Errorf("reply notification = %+v", n)
	}
	t.Logf("title %q message %q", n.Title, n.Message)
	// Mail copy.
	if ti, m, cta := qwNtMailCopy("en", "Work", [][2]string{{`"Ada" <a@x>`, "Hi"}}); ti != "Work" || m != "Ada: Hi" || cta != "View in Settings" {
		t.Errorf("mail copy %q %q %q", ti, m, cta)
	}
	if _, m, _ := qwNtMailCopy("zh", "W", [][2]string{{"a", ""}, {"Bob <b@x>", ""}}); m != "2 封新邮件，最新来自 Bob" {
		t.Errorf("zh mail copy %q", m)
	}
}

// TestE2EQwNtPlugin: the plugin input box, quick pick, confirm (three
// types) and the composer's status bar with its tooltip, from the stub
// entry points; light and dark.
func TestE2EQwNtPlugin(t *testing.T) {
	base := qwE2ESeed(t)
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.View, 1200, 800)
	tt.SetScale(2)
	a.Connect(base)
	defer a.Close()
	p.until(t, "connect", 20*time.Second, tt, func() bool { return a.connected && len(a.models) > 0 && a.defaultModel != "" })
	defer qwPlSetStatusBar(nil)
	// p2: the dialogs over the home screen, as the reference (pl-ref.mjs)
	// shows them; the status bar needs a thread, so it comes after the send.
	for _, scheme := range []string{"light", "dark"} {
		tt.SetDark(scheme == "dark")
		tt.Move(5, 700)
		// Input box with a default value (selected) and a prompt.
		var got *string
		qwPlShowInputBox(qwPlInputBoxRequest{RequestID: "i1", Title: "Rename tag", Prompt: "Enter a new name for the tag.", Placeholder: "Tag name", Value: "release"},
			func(v *string) { got = v })
		tt.Frame()
		tt.Advance(400 * time.Millisecond)
		shot(t, tt, scheme+"-pl-input")
		tt.Type("-2")
		tt.Key(0, ui.KeyEnter)
		tt.Advance(400 * time.Millisecond)
		if got == nil || *got != "-2" && *got != "release-2" {
			t.Errorf("input box response %v", got)
		} else {
			t.Logf("input box response %q", *got)
		}
		qwPlShowInputBox(qwPlInputBoxRequest{RequestID: "i2", Placeholder: "API key", Password: true}, func(*string) {})
		tt.Frame()
		tt.Advance(400 * time.Millisecond)
		tt.Type("secret")
		tt.Advance(100 * time.Millisecond)
		shot(t, tt, scheme+"-pl-input-password")
		qwPlDismiss("i2")
		tt.Frame()
		tt.Advance(400 * time.Millisecond)
		// Quick pick, the second row highlighted by keyboard.
		var picked any
		qwPlShowQuickPick(qwPlQuickPickRequest{RequestID: "q1", Title: "Choose a model", Placeholder: "Pick one to continue", Items: []qwPlQuickPickItem{
			{Label: "GPT-5", Description: "OpenAI", Value: "gpt"},
			{Label: "Claude Opus", Description: "Anthropic", Detail: "Best for long tasks", Value: "opus"},
			{Label: "Gemini", Value: "gemini"},
		}}, func(v any, ok bool) { picked = v })
		tt.Frame()
		tt.Advance(400 * time.Millisecond)
		tt.Key(0, ui.KeyDown)
		tt.Key(0, ui.KeyDown)
		tt.Advance(200 * time.Millisecond)
		shot(t, tt, scheme+"-pl-pick")
		tt.Key(0, ui.KeyEnter)
		tt.Advance(400 * time.Millisecond)
		if picked != "opus" {
			t.Errorf("quick pick = %v", picked)
		}
		for _, typ := range []string{"info", "warning", "danger"} {
			qwPlShowConfirm(qwPlConfirmRequest{RequestID: "c-" + typ, Title: "Delete 3 files?", Message: "This cannot be undone.", ConfirmLabel: "Delete", Type: typ}, func(bool) {})
			tt.Frame()
			tt.Advance(400 * time.Millisecond)
			shot(t, tt, scheme+"-pl-confirm-"+typ)
			qwPlDismiss("c-" + typ)
			tt.Frame()
			tt.Advance(400 * time.Millisecond)
		}
	}
	a.send("Say hi")
	qwE2EWaitReply(t, a, p, tt)
	for _, scheme := range []string{"light", "dark"} {
		tt.SetDark(scheme == "dark")
		tt.Move(5, 700)
		// Status bar in the composer, hovered with its tooltip.
		qwPlSetStatusBar([]qwPlStatusItem{
			{ID: "s1", PluginID: "wc", Text: "1,204 words", Tooltip: "Words in this conversation\nClick to refresh", Alignment: "left", Priority: 10, Visible: true},
			{ID: "s2", PluginID: "tm", Text: "⏱ 12:30", Alignment: "right", Visible: true},
			{ID: "s3", PluginID: "x", Text: "hidden", Visible: false},
		})
		tt.Frame()
		tt.Advance(300 * time.Millisecond)
		shot(t, tt, scheme+"-pl-status")
		if tt.HasText("hidden") {
			t.Error("invisible status item shown")
		}
		if r, ok := tt.Find("1,204 words"); ok {
			tt.Move(r.X+r.W/2, r.Y+r.H/2)
			tt.Advance(700 * time.Millisecond)
			shot(t, tt, scheme+"-pl-status-tip")
		} else {
			t.Errorf("status item missing: %v", tt.Texts())
		}
		tt.Move(5, 700)
		qwPlSetStatusBar(nil)
		tt.Frame()
		tt.Advance(300 * time.Millisecond)
	}
}
