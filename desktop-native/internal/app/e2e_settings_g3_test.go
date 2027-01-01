//go:build e2e

package app

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// TestE2EG3 shoots the imageGen / rtkSavings / prompts / memory /
// activity states the g3 reference script (ref1.mjs) shoots in Electron:
// the Prompts dialogs and rows, and the long tabs scrolled.
func TestE2EG3(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	llm := fakeLLM(t)
	body := fmt.Sprintf(`{"id":"fake","name":"Fake","type":"custom","apiKey":"x","baseURL":%q,"enabled":true,"models":["fake-1"],"apiFormat":"openai-chat"}`, llm)
	if resp, err := http.Post(base+"/api/providers", "application/json", bytes.NewReader([]byte(body))); err == nil {
		resp.Body.Close()
	}
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.SettingsView, 980, 740)
	tt.SetScale(2)
	a.Connect(base)
	defer a.Close()
	p.until(t, "settings + models", 20*time.Second, tt, func() bool {
		return a.settingsTree != nil && len(a.models) > 0 && a.sw.providersAsked
	})
	step := func() {
		select {
		case fn := <-p.ch:
			fn()
		default:
		}
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
		time.Sleep(2 * time.Millisecond)
	}
	// settle runs d of the tester's clock (8ms a frame), and at least as
	// long on the wall clock for the backend's answers.
	settle := func(d time.Duration) {
		end := time.Now().Add(d)
		for i := time.Duration(0); i < d || time.Now().Before(end); i += 8 * time.Millisecond {
			step()
		}
	}
	tab := func(id string) {
		a.sw.tab = id
		settle(800 * time.Millisecond)
	}
	center := func(s string) {
		if r, ok := tt.Find(s); ok {
			tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		} else {
			t.Logf("no %q", s)
		}
	}

	// Prompts: the Add dialog entering, at rest, and its error.
	tab("prompts")
	center("Add prompt")
	for i := 0; i < 8; i++ {
		shot(t, tt, fmt.Sprintf("p-add-anim-%d", i))
		for j := 0; j < 3; j++ { // ~25ms between shots
			step()
		}
	}
	settle(400 * time.Millisecond)
	shot(t, tt, "p-add")
	tt.ClickAt(629.8, 474) // the dialog's Save
	settle(300 * time.Millisecond)
	shot(t, tt, "p-add-err")
	tt.Key(0, ui.KeyEscape)
	settle(400 * time.Millisecond)

	for _, b := range []string{
		`{"name":"review","content":"Review the following code carefully. Point out bugs, risky patterns and missing tests, then suggest concrete fixes with short code snippets where it helps. Keep it brief."}`,
		`{"name":"translate_zh","content":"Translate to Chinese."}`,
	} {
		if resp, err := http.Post(base+"/api/prompts", "application/json", bytes.NewReader([]byte(b))); err == nil {
			resp.Body.Close()
		}
	}
	tab("rtkSavings")
	tab("prompts")
	settle(400 * time.Millisecond)
	shot(t, tt, "p-list")
	tt.Move(260.5+200-10, 168.8+5)
	settle(400 * time.Millisecond)
	shot(t, tt, "p-list-hover")
	tt.ClickAt(877.3+13, 168.8+13)
	settle(500 * time.Millisecond)
	shot(t, tt, "p-edit")
	tt.Key(0, ui.KeyEscape)
	settle(400 * time.Millisecond)
	tt.ClickAt(906.5+13, 168.8+13)
	settle(500 * time.Millisecond)
	shot(t, tt, "p-del")
	tt.Key(0, ui.KeyEscape)
	settle(400 * time.Millisecond)

	// Memory: the four at-rest scroll positions.
	tab("memory")
	settle(800 * time.Millisecond)
	shot(t, tt, "m-scroll-0")
	for _, y := range []string{"600", "1200", "1800"} {
		tt.Scroll(600, 400, 0, 600)
		settle(300 * time.Millisecond)
		shot(t, tt, "m-scroll-"+y)
	}
	tt.Scroll(600, 400, 0, -600)
	settle(300 * time.Millisecond)
	tt.ClickAt(330, 482) // the embedding model trigger
	settle(500 * time.Millisecond)
	shot(t, tt, "m2-embed-pop")
	tt.Key(0, ui.KeyEscape)
	settle(400 * time.Millisecond)

	// Activity: scrolled, the Clear button hovered, its AlertDialog.
	tab("activity")
	settle(600 * time.Millisecond)
	shot(t, tt, "a-scroll-0")
	tt.Scroll(600, 400, 0, 600)
	settle(300 * time.Millisecond)
	shot(t, tt, "a-scroll-600")
	tt.Scroll(600, 400, 0, 600)
	settle(300 * time.Millisecond)
	shot(t, tt, "a-scroll-828")
	tt.Move(607, 634)
	settle(300 * time.Millisecond)
	shot(t, tt, "a-clear-hover")
	tt.ClickAt(607, 634)
	for i := 0; i < 6; i++ {
		shot(t, tt, fmt.Sprintf("a-clear-anim-%d", i))
		for j := 0; j < 3; j++ {
			step()
		}
	}
	settle(400 * time.Millisecond)
	shot(t, tt, "a-clear")
	tt.Key(0, ui.KeyEscape)
	settle(400 * time.Millisecond)

	// RTK: the sandbox's empty state, then made-up stats for the overview,
	// charts and table (the sandbox has no rtk history).
	tab("rtkSavings")
	shot(t, tt, "r-scroll-0")
	rs := pageState[rtkState](&a.sw, "rtkSavings")
	rs.rtk = &api.RtkStats{Available: true,
		Summary:   api.RtkSummary{TotalCommands: 1234, TotalInputTokens: 2_400_000, TotalOutputTokens: 640_000, TotalSavedTokens: 1_760_000, AvgSavingsPct: 68.4, AvgTimeMs: 1530},
		Daily:     []api.RtkDayStats{{Date: "2026-10-01", SavedTokens: 20000, SavingsPct: 80}, {Date: "2026-10-02", SavedTokens: 52000, SavingsPct: 55}, {Date: "2026-10-03", SavedTokens: 9000, SavingsPct: 20}, {Date: "2026-10-04", SavedTokens: 0, SavingsPct: 0}, {Date: "2026-10-05", SavedTokens: 41000, SavingsPct: 74}},
		ByCommand: []api.RtkCommandStats{{Command: "git", SavedTokens: 900_000, AvgSavingsPct: 72.1}, {Command: "ls", SavedTokens: 400_000, AvgSavingsPct: 61}, {Command: "grep", SavedTokens: 120_000, AvgSavingsPct: 35.5}},
		Recent:    []api.RtkRecentCommand{{Timestamp: "2026-10-05T14:03:00Z", OriginalCmd: "git log --oneline -n 200 --stat", SavedTokens: 5400, SavingsPct: 81.2}, {Timestamp: "2026-10-05T13:50:00Z", OriginalCmd: "ls -la", SavedTokens: 320, SavingsPct: 44}, {Timestamp: "2026-10-05T13:41:00Z", OriginalCmd: "cat x", SavedTokens: 12, SavingsPct: 3}},
	}
	settle(300 * time.Millisecond)
	shot(t, tt, "r-data")
	tt.Scroll(600, 400, 0, 600)
	settle(300 * time.Millisecond)
	shot(t, tt, "r-data-2")

}
