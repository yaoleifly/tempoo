package app

import (
	"encoding/json"
	"testing"

	"github.com/egoist/mygo"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func ntTestMessage(t *testing.T, doc string) *api.Message {
	t.Helper()
	var m api.Message
	if err := json.Unmarshal([]byte(doc), &m); err != nil {
		t.Fatal(err)
	}
	return &m
}

// A finished reply that says only "(no output)" is hidden from the list,
// so it raises no notification either: a herdr · alma run's "(no output)"
// popped up as a macOS notification.
func TestQwNtReplyBodySkipsNoOutput(t *testing.T) {
	silent := ntTestMessage(t, `{"id":"m","message":{"id":"m","role":"assistant","parts":[{"type":"step-start"},{"type":"text","text":"(no output)"}]}}`)
	zh := ntTestMessage(t, `{"id":"m","message":{"id":"m","role":"assistant","parts":[{"type":"text","text":"（无输出）"}]}}`)
	real := ntTestMessage(t, `{"id":"m","message":{"id":"m","role":"assistant","parts":[{"type":"text","text":"Deployed.\n\nDetails follow."}]}}`)
	endsIn := ntTestMessage(t, `{"id":"m","message":{"id":"m","role":"assistant","parts":[{"type":"text","text":"Ran the linter twice, the second time (no output)"}]}}`)
	for _, c := range []struct {
		name     string
		msg      *api.Message
		overview string
		want     string
	}{
		{"silent reply", silent, "", ""},
		{"silent reply, zh", zh, "", ""},
		{"silent reply with an overview", silent, "Checked the logs", ""},
		{"overview is the sentinel", real, "(no output)", ""},
		{"overview, reply not found", nil, "  **(no output)** ", ""},
		{"real reply", real, "", "Deployed."},
		{"real reply, overview", real, "Shipped 0.4.1", "Shipped 0.4.1"},
		{"a reply ending in it still reads", endsIn, "", "Ran the linter twice, the second time (no output)"},
		{"nothing", nil, "", ""},
	} {
		if got := qwNtReplyBody(c.msg, c.overview); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestQwNtReplyBodyFinalPhaseAndThinkTags(t *testing.T) {
	multiStep := ntTestMessage(t, `{"id":"m","message":{"id":"m","role":"assistant","parts":[{"type":"step-start"},{"type":"text","text":"Checking logs first."},{"type":"tool-Bash","input":{}},{"type":"step-start"},{"type":"text","text":"Patching now."},{"type":"dynamic-tool","toolName":"Edit","input":{}},{"type":"step-start"},{"type":"text","text":"Fixed the crash.\n\n- a.go"}]}}`)
	toolOnlyPre := ntTestMessage(t, `{"id":"m","message":{"id":"m","role":"assistant","parts":[{"type":"text","text":"Running script..."},{"type":"tool-Bash","input":{}}]}}`)
	silentPre := ntTestMessage(t, `{"id":"m","message":{"id":"m","role":"assistant","parts":[{"type":"text","text":"(no output)"},{"type":"tool-Bash","input":{}}]}}`)
	completion := ntTestMessage(t, `{"id":"m","message":{"id":"m","role":"assistant","parts":[{"type":"text","text":"Working..."},{"type":"tool-AttemptCompletion","output":{"result":"All done.\n\nDetails"}}]}}`)
	inlineThink := ntTestMessage(t, `{"id":"m","message":{"id":"m","role":"assistant","parts":[{"type":"text","text":"<thought>Plan</thought>\n\nShipped v1.2.\n\nNotes"}]}}`)
	fencedThink := ntTestMessage(t, `{"id":"m","message":{"id":"m","role":"assistant","parts":[{"type":"text","text":"Use `+"`<think>`"+` tags carefully."}]}}`)
	for _, c := range []struct {
		name     string
		msg      *api.Message
		overview string
		want     string
	}{
		{"multi-step keeps final text", multiStep, "", "Fixed the crash."},
		{"multi-step overview wins", multiStep, "Custom summary", "Custom summary"},
		{"a turn ending on a tool gives the text before it", toolOnlyPre, "", "Running script..."},
		{"the sentinel before a last tool", silentPre, "", ""},
		{"AttemptCompletion result", completion, "", "All done."},
		{"inline think stripped", inlineThink, "", "Shipped v1.2."},
		{"inline prose mention preserved", fencedThink, "", "Use `<think>` tags carefully."},
	} {
		if got := qwNtReplyBody(c.msg, c.overview); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// Every notification entry (reply, herdr alert, plugin, approval) passes
// qwNtNotify or hdnSystem: one whose text is the sentinel shows neither
// the card nor the system's notification.
func TestNtSaysNothingSwallowed(t *testing.T) {
	use, show, chime, speak, newWin, wins := hdnUseSystem, hdnShow, qwNtChime, qwNtSpeak, qwNtNewWindow, qwNtWindows
	t.Cleanup(func() {
		hdnUseSystem, hdnShow, qwNtChime, qwNtSpeak, qwNtNewWindow, qwNtWindows = use, show, chime, speak, newWin, wins
		qwNt = qwNtManager{}
	})
	qwNtChime, qwNtSpeak = func() {}, func(*App, string) {}
	qwNtNewWindow = func(mygo.WindowOptions) *mygo.Window { return nil }
	qwNtWindows = func(*App) bool { return true }
	qwNt = qwNtManager{}
	shown := 0
	hdnShow = func(mygo.NotificationOptions, func(), func(string)) error {
		shown++
		return nil
	}
	a := New()
	for _, msg := range []string{"(no output)", "（无输出）", "_no output_", "(no output京)", "出力なし。"} {
		n := qwNtNotification{Title: "herdr · alma", Message: msg}
		hdnUseSystem = func() bool { return true }
		if !a.hdnSystem(n, hdnSpec{}) {
			t.Errorf("%q: hdnSystem left it to the card", msg)
		}
		hdnUseSystem = func() bool { return false }
		if id := a.qwNtNotify(n); id != "" || qwNtTop() != nil {
			t.Errorf("%q: card shown (%q)", msg, id)
		}
	}
	if shown != 0 {
		t.Fatalf("system notification shown %d times", shown)
	}
	// A real message still shows.
	if id := a.qwNtNotify(qwNtNotification{Title: "herdr · alma", Message: "Done: tests pass"}); id == "" || qwNtTop() == nil {
		t.Fatal("a real notification was swallowed")
	}
}
