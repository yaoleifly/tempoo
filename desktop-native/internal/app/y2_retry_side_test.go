package app

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// The Regenerate under a side chat's question, pressed: the answer it
// replaces is gone from the next frame on, not when the new one lands.
func TestRetryHidesInSideChat(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	a := ux34TabsApp(t)
	a.defaultModel = "p:m"
	a.models = []api.Model{{ProviderID: "p", ID: "m"}}
	a.socket = &api.Socket{}
	api.Gb1OnSend = func(*api.Socket, string, any) {}
	t.Cleanup(func() { api.Gb1OnSend = nil })
	tt := ui.NewTester(a.View, 1400, 820)
	tt.Frame()
	a.ux34Open("t1", "")
	featShot(t, tt, "retry-0")
	if !tt.HasText("Answer of s2.") {
		t.Fatalf("no side chat: %v", tt.Texts())
	}
	right := func(s string) (b ui.Rect) {
		for _, r := range tt.FindAll(s) {
			if r.X > b.X {
				b = r
			}
		}
		return b
	}
	q := right("Is the lock needed?")
	tt.Move(q.X+q.W/2, q.Y+q.H/2)
	featShot(t, tt, "retry-1")
	// The question's own Regenerate is the upper one in the dock.
	var b ui.Rect
	for _, r := range tt.FindAll("Regenerate") {
		if r.X > 1100 && (b.W == 0 || r.Y < b.Y) {
			b = r
		}
	}
	see := func(when string) {
		t.Helper()
		featShot(t, tt, "retry-x")
		if tt.HasText("Answer of s2.") {
			t.Fatalf("%s: the old answer is on the screen", when)
		}
	}
	var mu sync.Mutex
	var sent []string
	api.Gb1OnSend = func(_ *api.Socket, typ string, data any) {
		b, _ := json.Marshal(data)
		mu.Lock()
		sent = append(sent, typ+" "+string(b))
		mu.Unlock()
	}
	tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
	see("click")
	a.handleEvent(ev("thread_generating", map[string]any{"id": "s2", "isGenerating": true}))
	see("generating")
	// Again, on the same button: the answer is off the screen, so the
	// question is the last row now.
	tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
	see("clicked again")
	a.handleEvent(ev("thread_generating", map[string]any{"id": "s2", "isGenerating": false}))
	a.handleEvent(ev("generation_stopped", map[string]any{"threadId": "s2"}))
	see("the first turn stopped")
	a.handleEvent(ev("thread_generating", map[string]any{"id": "s2", "isGenerating": true}))
	see("generating again")
	for i := 0; i < 200; i++ {
		mu.Lock()
		n := len(sent)
		mu.Unlock()
		if n >= 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	retries := 0
	for _, s := range sent {
		if strings.Contains(s, `"retryOfMessageId":"s2-a"`) {
			retries++
		} else if strings.HasPrefix(s, "generate_response") {
			t.Errorf("sent %s", s)
		}
	}
	if retries != 2 {
		t.Errorf("%d retries of the answer sent, want 2: %q", retries, sent)
	}
	// The other chat on screen, the main one, keeps its answers.
	if got := len(a.shownMsgs(a.state("t1"))); got != len(a.state("t1").data.Messages) {
		t.Errorf("the main chat shows %d of its messages", got)
	}
}
