package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

const agyAskScreen = "Question 1/1: Which colour?\n\n%s 1. Red\n  2. Blue\n%s 3. %s\n\n  ↑/↓ Navigate · enter Select · esc Skip\n"

// agy's write-in row takes no words until Enter has opened its field: letters
// are dropped and a digit picks another row, so "teal 2" answered "Blue"
// (X: @EonLeehhhh).
func TestHdcWriteInWaitsForItsField(t *testing.T) {
	for _, tc := range []struct {
		name  string
		opens int // reads after Enter before the field shows; -1 never
		want  string
	}{
		{"opens", 2, `down,down,enter|"teal 2"|enter`},
		{"stays shut", -1, `down,down,enter`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			state, reads := "shut", 0
			var sent []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Method string `json:"method"`
					Params struct {
						Keys []string `json:"keys"`
						Text string   `json:"text"`
					} `json:"params"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("content-type", "application/json")
				out := map[string]any{"ok": true}
				switch req.Method {
				case "pane.read":
					if state == "entered" {
						if reads++; tc.opens >= 0 && reads > tc.opens {
							state = "open"
						}
					}
					s := fmt.Sprintf(agyAskScreen, ">", " ", "Write-in...")
					switch state {
					case "open":
						s = fmt.Sprintf(agyAskScreen, " ", ">", "Write-in reply...")
					case "done":
						s = "done"
					}
					out = map[string]any{"read": map[string]any{"text": s}}
				case "pane.send_keys":
					sent = append(sent, strings.Join(req.Params.Keys, ","))
					if state == "shut" {
						state = "entered"
					} else if state == "open" {
						state = "done"
					}
				case "pane.send_text":
					if state != "open" {
						t.Errorf("typed %q while the field was %s", req.Params.Text, state)
					}
					sent = append(sent, fmt.Sprintf("%q", req.Params.Text))
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"result": out})
			}))
			t.Cleanup(srv.Close)

			var ui sync.Mutex
			a := New()
			t.Cleanup(a.Close)
			a.post = func(fn func()) {
				ui.Lock()
				defer ui.Unlock()
				fn()
			}
			ps := &hdcPaneSt{
				sel: &hdcSel{
					HostID:  "local",
					Backend: herdr.NewChatBackend("local", srv.URL),
					Pane:    herdr.ChatPane{ID: "p2", Agent: "agy", AgentStatus: "blocked"},
				},
				prompt: hdcPromptSt{gen: 1, mounted: true},
			}
			ps.prompt.screen = fmt.Sprintf(agyAskScreen, ">", " ", "Write-in...")
			ps.prompt.prompt = ps.readPrompt(ps.prompt.screen)
			p := ps.prompt.prompt
			if p == nil || len(p.Options) != 3 || !p.IsFreeText(2) {
				t.Fatalf("prompt = %+v", p)
			}
			ui.Lock()
			a.hdcPromptChoose(ps, 2, p, func() {})
			if ps.prompt.editing != "3" || ps.prompt.draft != "" {
				t.Errorf("a pick of the row opens an empty field: editing %q, draft %q", ps.prompt.editing, ps.prompt.draft)
			}
			a.hdcPromptType(ps, "teal 2", 2, p)
			ui.Unlock()

			told := func() bool {
				ui.Lock()
				defer ui.Unlock()
				for _, it := range a.toasts {
					if strings.Contains(it.title, "were not sent") {
						return true
					}
				}
				return false
			}
			for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(15 * time.Millisecond) {
				mu.Lock()
				done := state == "done"
				mu.Unlock()
				if done || told() {
					break
				}
			}
			mu.Lock()
			got := strings.Join(sent, "|")
			mu.Unlock()
			if got != tc.want {
				t.Errorf("sent %s, want %s", got, tc.want)
			}
			if told() != (tc.opens < 0) {
				t.Errorf("said the words were not sent: %v", told())
			}
		})
	}
}
