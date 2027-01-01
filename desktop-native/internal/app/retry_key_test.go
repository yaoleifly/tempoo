package app

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// retryRig is a chat whose sends are kept instead of sent.
type retryRig struct {
	a    *App
	id   string
	tt   *ui.Tester
	mu   sync.Mutex
	sent []string
}

func newRetryRig(t *testing.T, last api.Message) *retryRig {
	t.Helper()
	r := &retryRig{}
	r.a, _ = liveApp()
	r.a.defaultModel = "p:m"
	r.id = r.a.current
	r.a.handleEvent(ev("message_added", mustMsg("m1", "user", "hello", 0)))
	if last.ID != "" {
		r.a.handleEvent(ev("message_added", last))
	}
	r.a.socket = &api.Socket{}
	api.Gb1OnSend = func(_ *api.Socket, typ string, data any) {
		b, _ := json.Marshal(data)
		r.mu.Lock()
		r.sent = append(r.sent, typ+" "+string(b))
		r.mu.Unlock()
	}
	t.Cleanup(func() { api.Gb1OnSend = nil })
	r.tt = ui.NewTester(r.a.View, 1100, 760)
	for i := 0; i < 3; i++ {
		r.tt.Frame()
	}
	return r
}

// press is F5, then what was sent (the write is on its own goroutine).
func (r *retryRig) press(k ui.Key, want int) []string {
	r.tt.Key(0, k)
	r.tt.Frame()
	for i := 0; i < 100; i++ {
		r.mu.Lock()
		n := len(r.sent)
		r.mu.Unlock()
		if n >= want && want > 0 || want == 0 && i > 5 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.sent...)
}

// retryReply is an assistant's reply that ended as end, with a tool in
// state when that is not "".
func retryReply(t *testing.T, end, state string) api.Message {
	t.Helper()
	parts := []api.Part{{Type: "text", Text: "half an ans"}}
	if state != "" {
		parts = append(parts, api.Part{Type: "tool-Bash", ToolCallID: "c1", State: state, Input: json.RawMessage(`{"command":"ls"}`)})
	}
	meta := map[string]any{}
	if end != "" {
		meta["turnEndReason"] = end
	}
	m := makeMsg(t, "m2", parts, meta)
	one := 1
	m.Metadata.Depth = &one
	return m
}

func TestRetryTurnOf(t *testing.T) {
	user := makeMsg(t, "u", []api.Part{{Type: "text", Text: "hi"}}, nil)
	user.Message.Role = "user"
	fail := makeMsg(t, "genfail-1", []api.Part{{Type: "text", Text: "boom"}}, map[string]any{"turnEndReason": "error"})
	fail.Message.ID = "genfail-1"
	stopped := makeMsg(t, "s", []api.Part{{Type: "text", Text: "x"}}, map[string]any{"stopped": true})
	for _, c := range []struct {
		name       string
		last       api.Message
		lastError  string
		generating bool
		want       retryTurnKind
	}{
		{"no answer", user, "", false, retryTurnAgain},
		{"no answer yet", user, "", true, retryTurnNone},
		{"error row", fail, "", false, retryTurnAgain},
		{"ended well", retryReply(t, "stop", "output-available"), "", false, retryTurnNone},
		{"no reason kept", retryReply(t, "", ""), "", false, retryTurnNone},
		{"cut off", retryReply(t, "error", ""), "", false, retryTurnAgain},
		{"cut off in its first step", retryReply(t, "error", "output-error"), "", false, retryTurnAgain},
		{"cut off after a step", retryReply(t, "error", "output-available"), "", false, retryTurnContinue},
		{"aborted after a step", retryReply(t, "abort", "output-available"), "", false, retryTurnContinue},
		{"error card up", retryReply(t, "", ""), "stream dropped", false, retryTurnAgain},
		{"stopped", stopped, "", false, retryTurnAgain},
	} {
		ts := miState(c.last)
		ts.lastError = c.lastError
		if got := retryTurnOf(ts, c.generating); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if retryTurnOf(nil, false) != retryTurnNone || retryTurnOf(&threadState{}, false) != retryTurnNone {
		t.Error("an empty chat has nothing to retry")
	}
}

// F5 answers the message again when the reply was cut off before any step
// was done, with the caret in the composer and a draft that stays.
func TestF5RetriesInterruptedTurn(t *testing.T) {
	r := newRetryRig(t, retryReply(t, "error", ""))
	r.a.chatComposerFocus()
	r.tt.Frame()
	r.tt.Type("my draft")
	r.tt.Frame()
	if !r.tt.HasText("F5") {
		t.Error("the notice doesn't show the key")
	}
	got := r.press(ui.KeyF5, 1)
	if len(got) != 1 || !strings.HasPrefix(got[0], "generate_response") || !strings.Contains(got[0], `"retryOfMessageId":"m2"`) {
		t.Fatalf("F5 sent %q", got)
	}
	if d := r.a.draft[r.id]; strings.Contains(got[0], "my draft") || d != "my draft" {
		t.Errorf("the draft was touched: %q, %q", d, got)
	}
	// A held key repeats before the server says the chat is answering.
	r.a.states[r.id].redo = nil
	if got = r.press(ui.KeyF5, 0); len(got) != 1 {
		t.Errorf("a held key sent %q", got)
	}
}

// With finished steps the turn goes on from them.
func TestF5ContinuesFromFinishedSteps(t *testing.T) {
	r := newRetryRig(t, retryReply(t, "error", "output-available"))
	got := r.press(ui.KeyF5, 1)
	if len(got) != 1 || strings.Contains(got[0], "retryOfMessageId") || !strings.Contains(got[0], `"text":"Continue"`) {
		t.Fatalf("F5 sent %q", got)
	}
}

// A message nobody answered is answered.
func TestF5AnswersUnansweredMessage(t *testing.T) {
	r := newRetryRig(t, api.Message{})
	got := r.press(ui.KeyF5, 1)
	if len(got) != 1 || !strings.Contains(got[0], `"regenerate":true`) {
		t.Fatalf("F5 sent %q", got)
	}
}

// Nothing was cut off, or the chat is answering: F5 does nothing.
func TestF5LeavesGoodRepliesAlone(t *testing.T) {
	r := newRetryRig(t, retryReply(t, "stop", "output-available"))
	if got := r.press(ui.KeyF5, 0); len(got) != 0 {
		t.Fatalf("F5 over a finished reply sent %q", got)
	}
	r = newRetryRig(t, retryReply(t, "error", ""))
	r.a.generating[r.id] = true
	if got := r.press(ui.KeyF5, 0); len(got) != 0 {
		t.Fatalf("F5 while answering sent %q", got)
	}
	r = newRetryRig(t, retryReply(t, "error", ""))
	r.a.bots.rooms = []api.BotRoom{{ThreadID: r.id}}
	if r.a.retryTurnKind(r.id) != retryTurnNone {
		t.Fatal("a room has no turn to run again")
	}
}

// The binding is the settings page's: another key, or none.
func TestRetryTurnBinding(t *testing.T) {
	r := newRetryRig(t, retryReply(t, "error", ""))
	set := func(v string) {
		r.a.settingsTree = map[string]any{"keybindings": map[string]any{"quickChat": "", "retryTurn": v}}
		r.a.redrawAll()
		r.tt.Frame()
	}
	set("")
	if got := r.press(ui.KeyF5, 0); len(got) != 0 {
		t.Fatalf("a cleared binding sent %q", got)
	}
	if _, ok := r.a.retryTurnFnKey(); ok {
		t.Error("a cleared binding keeps no key in the terminal")
	}
	set("F7")
	if k, ok := r.a.retryTurnFnKey(); !ok || k != ui.KeyF7 {
		t.Errorf("the terminal keeps %v %v, want F7", k, ok)
	}
	if got := r.press(ui.KeyF5, 0); len(got) != 0 {
		t.Fatalf("F5 after rebinding sent %q", got)
	}
	if got := r.press(ui.KeyF7, 1); len(got) != 1 {
		t.Fatalf("F7 sent %q", got)
	}
}

// A focused terminal keeps the key; the chat gets it once it is left.
func TestF5StaysInFocusedTerminal(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	t.Setenv("ALMA_DATA_DIR", t.TempDir())
	r := newRetryRig(t, retryReply(t, "error", ""))
	tr := newArtTermSizeRig(t)
	tr.a.artOpen(artTabTerminal)
	tr.until(t, "terminal", func() bool {
		if ss := tr.s.term.activeSession(); ss != nil {
			return ss.fitCols > 0
		}
		// The workspace the app looks up by itself answers nothing here
		// and may come after the rig's own.
		if tr.s.wsID == "" {
			tr.s.wsID, tr.s.threadID = "w1", tr.a.current
			tr.a.artTermCreate(tr.s)
		}
		return false
	})
	tr.a.handleEvent(ev("message_added", mustMsg("m1", "user", "hello", 0)))
	tr.a.handleEvent(ev("message_added", retryReply(t, "error", "")))
	tr.a.defaultModel = "p:m"
	tr.a.socket = &api.Socket{}
	r.a, r.tt = tr.a, tr.tt
	tr.s.term.focusReq = true
	tr.frames(3)
	if tr.a.retryTurnKind(tr.a.current) != retryTurnAgain {
		t.Fatal("nothing to retry: the test shows nothing")
	}
	if got := r.press(ui.KeyF5, 0); len(got) != 0 {
		t.Fatalf("the terminal's F5 sent %q", got)
	}
	tr.a.chatComposerFocus()
	tr.frames(3)
	if got := r.press(ui.KeyF5, 1); len(got) != 1 {
		t.Fatalf("F5 in the chat sent %q", got)
	}
}

// retryButton is the box of the button labeled label, and of its label.
func (r *retryRig) retryButton(t *testing.T, label string) (btn, text ui.Rect) {
	t.Helper()
	all := r.tt.FindAll(label)
	if len(all) == 0 {
		t.Fatalf("no %q button in %q", label, r.tt.Texts())
	}
	btn, text = all[0], all[0]
	for _, b := range all {
		if b.W > btn.W {
			btn = b
		}
		if b.W < text.W {
			text = b
		}
	}
	return btn, text
}

// The key is inside its button, clear of the label and of the edges: beside
// it, the ground the button gets under the pointer ran into the key.
func TestRetryKeyInsideItsButton(t *testing.T) {
	for _, c := range []struct {
		name, state, lastError, label string
	}{
		{"notice, again", "", "", "Retry"},
		{"notice, continue", "output-available", "", "Continue"},
		{"card, again", "", "stream dropped", "Retry"},
		{"card, continue", "output-available", "stream dropped", "Continue"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRetryRig(t, retryReply(t, "error", c.state))
			r.a.state(r.id).lastError = c.lastError
			for i := 0; i < 5; i++ {
				r.tt.Advance(100 * time.Millisecond)
				r.tt.Frame()
			}
			keys := r.tt.FindAll("F5")
			if len(keys) != 1 {
				t.Fatalf("%d keys shown, want 1", len(keys))
			}
			key := keys[0]
			btn, text := r.retryButton(t, c.label)
			if key.X < btn.X || key.X+key.W > btn.X+btn.W-3 || key.Y < btn.Y+2 || key.Y+key.H > btn.Y+btn.H-2 {
				t.Errorf("key %+v is not inside the button %+v", key, btn)
			}
			if key.X < text.X+text.W+3 {
				t.Errorf("key %+v touches the label %+v", key, text)
			}
			r.tt.ClickAt(key.X+key.W/2, key.Y+key.H/2)
			if got := r.press(ui.KeyF12, 1); len(got) != 1 {
				t.Errorf("a click on the key sent %q", got)
			}
		})
	}
}

// The search panel lists it only while there is something to retry, with
// its key.
func TestPaletteRetryTurn(t *testing.T) {
	has := func(r *retryRig) bool {
		r.a.openPalette()
		r.tt.Frame()
		r.tt.Type("interrupted")
		for i := 0; i < 5; i++ {
			r.tt.Advance(100 * time.Millisecond)
			r.tt.Frame()
		}
		return r.tt.HasText("Retry interrupted turn")
	}
	if !has(newRetryRig(t, retryReply(t, "error", ""))) {
		t.Error("no entry for a cut-off turn")
	}
	if has(newRetryRig(t, retryReply(t, "stop", ""))) {
		t.Error("an entry after a finished reply")
	}
}

// ALMA_SHOTS=<dir> saves the notice, the error card and the settings row.
func TestRetryTurnShots(t *testing.T) {
	dir := os.Getenv("ALMA_SHOTS")
	if dir == "" {
		t.Skip("ALMA_SHOTS not set")
	}
	save := func(tt *ui.Tester, name string) {
		tt.SetScale(2)
		for i := 0; i < 30; i++ {
			tt.Advance(50 * time.Millisecond)
			tt.Frame()
		}
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	hover := func(r *retryRig, s string) {
		b, ok := r.tt.Find(s)
		if !ok {
			t.Fatalf("no %q to point at", s)
		}
		r.tt.Move(b.X+b.W/2, b.Y+b.H/2)
	}
	for _, lang := range []string{"en", "zh"} {
		fxWithLang(t, lang)
		for _, dark := range []bool{false, true} {
			sfx := "-" + lang
			if dark {
				sfx += "-dark"
			}
			r := newRetryRig(t, retryReply(t, "error", ""))
			r.tt.SetDark(dark)
			save(r.tt, "notice-again"+sfx)
			hover(r, "F5")
			save(r.tt, "notice-again-hover"+sfx)
			r = newRetryRig(t, retryReply(t, "error", "output-available"))
			r.tt.SetDark(dark)
			save(r.tt, "notice-continue"+sfx)
			r.a.state(r.id).lastError = "stream error: connection reset by peer"
			save(r.tt, "card"+sfx)
			hover(r, "F5")
			save(r.tt, "card-hover"+sfx)
		}
		h := newSettingsHarness(t, "keybindings", 1600)
		h.frames(20)
		save(h.tt, "keys-"+lang)
	}
}
