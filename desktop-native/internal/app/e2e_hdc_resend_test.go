//go:build e2e

package app

// Retry and Edit on a sent message (hdc_resend.go): Retry rewinds the
// conversation alone and sends the message again; Edit puts it in the box
// under an Edit strip, Esc leaves it with the draft back, and sending the
// changed one rewinds and sends that. From the press on the old turn is off
// the screen, though the computer takes its time (postmortem/803).

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestE2EHdcResend(t *testing.T) {
	const msg, reply = "Add a test for the reset broadcast.", "All 14 tests pass."
	var mu sync.Mutex
	var rewinds []map[string]string
	var prompts []string
	back := make(chan struct{}) // closed: the computer has gone back
	hdcE2EMux = func(mux *http.ServeMux) {
		mux.HandleFunc("/api/herdr/rewind", func(rw http.ResponseWriter, r *http.Request) {
			var body map[string]string
			json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			rewinds = append(rewinds, body)
			mu.Unlock()
			<-back
			rw.Header().Set("Content-Type", "application/json")
			json.NewEncoder(rw).Encode(map[string]any{"ok": true, "text": msg})
		})
	}
	hdcE2ERPC = func(method string, params map[string]any) {
		if method == "agent.prompt" {
			s, _ := params["text"].(string)
			mu.Lock()
			prompts = append(prompts, s)
			mu.Unlock()
		}
	}
	// The transcript once a message has gone again: that one alone, in
	// another session.
	hdcE2EChatPage = func(r *http.Request) any {
		mu.Lock()
		defer mu.Unlock()
		n := len(prompts)
		if n == 0 || r.URL.Query().Get("pane") != "p2" {
			return nil
		}
		return map[string]any{"session_id": fmt.Sprint("s", n), "page": map[string]any{"start": 0, "end": 1, "items": []any{
			map[string]any{"id": fmt.Sprint("u", n+1), "kind": "user", "text": prompts[n-1], "time": "2026-11-02T09:02:00Z"},
		}}}
	}
	hdcE2EChatPush, hdcE2EChatPushPane = make(chan []byte), "p2"
	t.Cleanup(func() {
		hdcE2EMux, hdcE2ERPC, hdcE2EChatPage = nil, nil, nil
		hdcE2EChatPush, hdcE2EChatPushPane = nil, "p1"
	})
	hdcE2EToasts = true
	t.Cleanup(func() { hdcE2EToasts = false })

	e := hdcE2ESetup(t, false)
	tt := e.tt
	e.cur = "p2"
	e.until(t, "idle transcript", func() bool { return tt.HasText(msg) })
	hover := func() {
		r := e.find(t, msg)
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		e.idle(400 * time.Millisecond)
	}
	hover()
	shot(t, tt, "resend-actions-light")

	// Retry: the conversation alone goes back, and the message goes again.
	if err := tt.Click("Retry"); err != nil {
		t.Fatalf("%v; texts: %v", err, tt.Texts())
	}
	e.until(t, "the old reply gone", func() bool { return !tt.HasText(reply) })
	if !tt.HasText(msg) {
		t.Fatalf("the message went with it; texts: %v", tt.Texts())
	}
	shot(t, tt, "resend-pressed-light")
	mu.Lock()
	if len(prompts) != 0 {
		t.Fatal("sent before the computer went back")
	}
	mu.Unlock()
	close(back)
	e.until(t, "rewound and sent", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(rewinds) == 1 && len(prompts) == 1
	})
	mu.Lock()
	if g := rewinds[0]; g["pane_id"] != "p2" || g["message_id"] != "u1" || g["mode"] != "conversation" || prompts[0] != msg {
		t.Fatalf("rewind %v, prompt %q", g, prompts[0])
	}
	mu.Unlock()

	// Edit: the message in the box under the strip; the draft waits.
	s := e.a.hdcSt()
	var d *hdcDraft
	for k, x := range s.drafts {
		if k == "p2" || strings.HasSuffix(k, ":p2") {
			d = x
		}
	}
	if d == nil {
		t.Fatalf("no draft for p2 in %v", s.drafts)
	}
	e.until(t, "the send done", func() bool { return !d.sending })
	store := s.store
	hdcE2EChatPush <- []byte(`{"type":"session_changed"}`)
	e.until(t, "the new turn's transcript", func() bool {
		items := store.State().Items
		return len(items) == 1 && items[0].ID == "u2"
	})
	d.text = "half a thought"
	hover()
	if err := tt.Click("Edit"); err != nil {
		t.Fatalf("%v; texts: %v", err, tt.Texts())
	}
	e.idle(400 * time.Millisecond)
	if d.edit != "u2" || d.text != msg {
		t.Fatalf("edit %q text %q", d.edit, d.text)
	}
	tt.Move(640, 5)
	e.idle(500 * time.Millisecond)
	shot(t, tt, "resend-edit-light")
	tt.Key(0, ui.KeyEscape)
	e.idle(300 * time.Millisecond)
	if d.edit != "" || d.text != "half a thought" {
		t.Fatalf("Esc: edit %q text %q", d.edit, d.text)
	}

	// Edit again, change it, send: rewound, the new words sent, the draft back.
	hover()
	if err := tt.Click("Edit"); err != nil {
		t.Fatal(err)
	}
	e.idle(300 * time.Millisecond)
	tt.Type(" Cover the reset reason too.")
	e.idle(200 * time.Millisecond)
	tt.Key(0, ui.KeyEnter)
	e.until(t, "the edit sent", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(prompts) == 2
	})
	mu.Lock()
	if len(rewinds) != 2 || rewinds[1]["mode"] != "conversation" || prompts[1] != msg+" Cover the reset reason too." {
		t.Fatalf("rewinds %v prompts %q", rewinds, prompts)
	}
	mu.Unlock()
	e.until(t, "the draft back", func() bool { return d.edit == "" && d.text == "half a thought" })
}
