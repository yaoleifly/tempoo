//go:build e2e

package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// A herdr chat's scheduled send: the clock in the composer opens the
// thread's dialog on what is typed, Enter sets it (PUT) and empties the
// composer, the banner over the composer shows it, a click on it opens the
// dialog again, Send now PUTs it due now and the X takes it off (DELETE).
func TestE2EHdcScheduledSend(t *testing.T) {
	var mu sync.Mutex
	var puts []map[string]any
	var dels []string
	var cur *herdr.PaneScheduledSend // the server's, as the pane's snapshot shows it
	hdcE2EMux = func(mux *http.ServeMux) {
		mux.HandleFunc("/api/herdr/scheduled-send", func(rw http.ResponseWriter, r *http.Request) {
			rw.Header().Set("Content-Type", "application/json")
			mu.Lock()
			defer mu.Unlock()
			switch r.Method {
			case http.MethodPut:
				var b map[string]any
				_ = json.NewDecoder(r.Body).Decode(&b)
				puts = append(puts, b)
				at, _ := b["at"].(float64)
				text, _ := b["text"].(string)
				cur = &herdr.PaneScheduledSend{Text: text, At: int64(at), CreatedAt: time.Now().UnixMilli()}
				_ = json.NewEncoder(rw).Encode(map[string]any{"result": map[string]any{"text": text, "at": int64(at), "created_at": cur.CreatedAt}})
			case http.MethodDelete:
				dels = append(dels, r.URL.Query().Get("pane_id"))
				_ = json.NewEncoder(rw).Encode(map[string]any{"cancelled": cur != nil})
				cur = nil
			default:
				_ = json.NewEncoder(rw).Encode(map[string]any{"result": nil})
			}
		})
	}
	t.Cleanup(func() { hdcE2EMux = nil })
	e := hdcE2ESetup(t, false)
	prev := hdcTestSelect
	hdcTestSelect = func(a *App) *hdcSel {
		s := prev(a)
		if s != nil {
			mu.Lock()
			s.Pane.ScheduledSend = cur
			mu.Unlock()
		}
		return s
	}
	tt := e.tt
	e.cur = "p2"
	tt.Frame()
	e.until(t, "idle chat", func() bool { return e.offers("Run the tests") })

	// Nothing typed: the clock is off.
	ps := e.a.hdcSt().panes["local:p2"]
	if ps == nil {
		t.Fatal("no pane state for p2")
	}
	clock := e.find(t, "Schedule a send…")
	tt.ClickAt(clock.X+clock.W/2, clock.Y+clock.H/2)
	e.idle(400 * time.Millisecond)
	if ssDlg.open {
		t.Fatal("the clock opened the dialog with nothing typed")
	}

	r := e.find(t, "Attach files") // the textarea is above the toolbar
	tt.ClickAt(r.X+200, r.Y-25)
	e.idle(200 * time.Millisecond)
	tt.Type("继续 after the reset")
	e.idle(200 * time.Millisecond)
	tt.ClickAt(clock.X+clock.W/2, clock.Y+clock.H/2)
	e.until(t, "the dialog", func() bool { return tt.HasText("Schedule a send") && tt.HasText("1 hour") })
	if ssDlg.hd != ps || ssDlg.text != "继续 after the reset" || !ssDlg.fromDraft {
		t.Fatalf("dialog: hd=%v text=%q fromDraft=%v", ssDlg.hd == ps, ssDlg.text, ssDlg.fromDraft)
	}
	tt.Move(640, 5)
	e.idle(400 * time.Millisecond)
	shot(t, tt, "hdc-schedsend-picker")

	if err := tt.Click("3 hours"); err != nil {
		t.Fatal(err)
	}
	e.idle(200 * time.Millisecond)
	want := time.Now().Add(3 * time.Hour)
	sent := false
	for _, s := range tt.Texts() {
		if strings.HasPrefix(s, "Send at ") {
			if err := tt.Click(s); err != nil {
				t.Fatal(err)
			}
			sent = true
			break
		}
	}
	if !sent {
		t.Fatalf("no Send at button; texts: %s", strings.Join(tt.Texts(), " | "))
	}
	e.until(t, "the PUT", func() bool { mu.Lock(); defer mu.Unlock(); return len(puts) == 1 })
	mu.Lock()
	put := puts[0]
	mu.Unlock()
	at, _ := put["at"].(float64)
	if put["pane_id"] != "p2" || put["text"] != "继续 after the reset" || time.UnixMilli(int64(at)).Sub(want).Abs() > 2*time.Minute {
		t.Fatalf("PUT body: %v (want at ≈ %v)", put, want)
	}
	banner := func() (ui.Rect, bool) {
		for _, s := range tt.Texts() {
			if strings.HasPrefix(s, "Sends “继续 after the reset”") {
				return tt.Find(s)
			}
		}
		return ui.Rect{}, false
	}
	e.until(t, "the banner", func() bool { _, ok := banner(); return ok && !ssDlg.open })
	if d := e.a.hdcSt().draft(ps.key); d.text != "" {
		t.Fatalf("the composer kept %q", d.text)
	}
	tt.Move(640, 5)
	e.idle(400 * time.Millisecond)
	shot(t, tt, "hdc-schedsend-strip")

	// A click on it opens the dialog on it.
	b, _ := banner()
	tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
	e.until(t, "the dialog again", func() bool { return ssDlg.open })
	if ssDlg.text != "继续 after the reset" || ssDlg.fromDraft {
		t.Fatalf("edit: text=%q fromDraft=%v", ssDlg.text, ssDlg.fromDraft)
	}
	tt.Key(0, ui.KeyEscape)
	e.idle(500 * time.Millisecond)
	if ssDlg.open {
		t.Fatal("Esc left the dialog open")
	}
	if !tt.HasText("Send now") {
		t.Fatalf("no Send now; texts: %s", strings.Join(tt.Texts(), " | "))
	}

	// Send now: the same send, due now.
	sn := e.find(t, "Send now")
	tt.Move(sn.X+sn.W/2, sn.Y+sn.H/2)
	e.idle(200 * time.Millisecond)
	tt.ClickAt(sn.X+sn.W/2, sn.Y+sn.H/2)
	e.idle(300 * time.Millisecond)
	if !ps.ss.set || ps.ss.v != nil {
		t.Fatalf("Send now did not hide the banner: %+v; texts: %s", ps.ss, strings.Join(tt.Texts(), " | "))
	}
	e.until(t, "the PUT due now", func() bool { mu.Lock(); defer mu.Unlock(); return len(puts) == 2 })
	mu.Lock()
	now := puts[1]
	mu.Unlock()
	at, _ = now["at"].(float64)
	if now["text"] != "继续 after the reset" || time.Since(time.UnixMilli(int64(at))).Abs() > time.Minute {
		t.Fatalf("Send now body: %v", now)
	}

	// Set from elsewhere, then taken off here.
	mu.Lock()
	cur = &herdr.PaneScheduledSend{Text: "Continue", At: time.Now().Add(time.Hour).UnixMilli()}
	mu.Unlock()
	ps.ss = hdcSsSt{}
	tt.Frame()
	e.until(t, "the other banner", func() bool { return tt.HasText("Cancel scheduled send") })
	if err := tt.Click("Cancel scheduled send"); err != nil {
		t.Fatal(err)
	}
	e.until(t, "the DELETE", func() bool { mu.Lock(); defer mu.Unlock(); return len(dels) == 1 })
	if dels[0] != "p2" {
		t.Fatalf("DELETE pane_id %q", dels[0])
	}
	if tt.HasText("Cancel scheduled send") {
		t.Fatal("the banner stayed after cancel")
	}
}
