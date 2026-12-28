package herdr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// A resend stops a working agent, asks for the rewind again while the
// host still sees it busy, then sends once the reopened agent is ready.
func TestResendWaitsForBusyAndNotReady(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	rewinds, prompts := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		defer mu.Unlock()
		enc := json.NewEncoder(w)
		switch r.URL.Path {
		case "/api/herdr/rewind":
			rewinds++
			calls = append(calls, "rewind:"+body["mode"].(string))
			if rewinds < 3 {
				_ = enc.Encode(map[string]any{"error": map[string]any{"code": "agent_busy", "message": "busy"}})
				return
			}
			_ = enc.Encode(map[string]any{"ok": true, "text": "fix the bug"})
		case "/api/herdr/rpc":
			m := body["method"].(string)
			calls = append(calls, m)
			if m == "agent.prompt" {
				prompts++
				switch prompts {
				case 1:
					_ = enc.Encode(map[string]any{"error": map[string]any{"code": "agent_not_ready", "message": "warming up"}})
					return
				case 2:
					_ = enc.Encode(map[string]any{"error": map[string]any{"code": "unavailable", "message": "terminal is still starting"}})
					return
				}
			}
			_ = enc.Encode(map[string]any{"result": map[string]any{}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	b := NewChatBackend("local", srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	res, err := b.RewindForResend(ctx, "p1", "m1", true)
	if err != nil || res.Text != "fix the bug" {
		t.Fatalf("rewind = %+v, %v", res, err)
	}
	if err := b.PromptWhenReady(ctx, "p1", res.Text); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	want := []string{"pane.send_keys", "rewind:conversation", "rewind:conversation", "rewind:conversation", "agent.prompt", "agent.prompt", "agent.prompt"}
	if len(calls) != len(want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("calls = %v, want %v", calls, want)
		}
	}
}

// Any other refusal comes back at once, as its sentence.
func TestResendOtherErrorsAtOnce(t *testing.T) {
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "message_not_found", "message": "x"}})
	}))
	defer srv.Close()
	b := NewChatBackend("local", srv.URL)
	_, err := b.RewindForResend(context.Background(), "p1", "m1", false)
	if err == nil || RewindBusy(err) || err.Error() != RewindErrorMessage("message_not_found", "x") || n != 1 {
		t.Fatalf("err = %v after %d calls", err, n)
	}
}

// A busy agent that never settles gives up after ResendWait.
func TestResendGivesUp(t *testing.T) {
	old := ResendWait
	ResendWait = 800 * time.Millisecond
	defer func() { ResendWait = old }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "agent_busy", "message": "busy"}})
	}))
	defer srv.Close()
	b := NewChatBackend("local", srv.URL)
	start := time.Now()
	_, err := b.RewindForResend(context.Background(), "p1", "m1", false)
	if !RewindBusy(err) || time.Since(start) > 5*time.Second {
		t.Fatalf("err = %v after %v", err, time.Since(start))
	}
}

// Stop presses Esc again while the screen still shows the agent at work (a
// menu or vim's insert mode took the first), and no more once it stopped.
// An Esc that never reached the host is an error (Discord: tuantuantrader).
func TestStopTurnPressesEscAgainWhileItWorks(t *testing.T) {
	old := StopLooks
	StopLooks = []time.Duration{5 * time.Millisecond, 5 * time.Millisecond}
	defer func() { StopLooks = old }()
	const working = "✻ Onioning… (22s · ↓ 767 tokens)\n\n────\n❯ \n────"
	const idle = "✻ Sautéed for 2s · done 11:01 PM\n\n────\n❯ \n────"
	for name, c := range map[string]struct {
		stopsAt, want int
		fail          bool
	}{
		"the first is enough": {stopsAt: 1, want: 1},
		"the second stops it": {stopsAt: 2, want: 2},
		"it never stops":      {stopsAt: 99, want: 3},
		"the host refuses":    {want: 1, fail: true},
	} {
		escs := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			enc := json.NewEncoder(w)
			if body["method"] == "pane.send_keys" {
				escs++
				if c.fail {
					_ = enc.Encode(map[string]any{"error": map[string]any{"message": "no such pane"}})
					return
				}
				_ = enc.Encode(map[string]any{"result": map[string]any{}})
				return
			}
			screen := working
			if escs >= c.stopsAt {
				screen = idle
			}
			_ = enc.Encode(map[string]any{"result": map[string]any{"read": map[string]any{"text": screen}}})
		}))
		err := NewChatBackend("local", srv.URL).StopTurn(context.Background(), "p1")
		srv.Close()
		if escs != c.want || (err != nil) != c.fail {
			t.Errorf("%s: %d Escs, want %d; err %v", name, escs, c.want, err)
		}
	}
}

// ⌘Enter's stop returns when the turn has ended, not a moment after Esc:
// the message went into the turn still winding down (yetone/alma#393).
func TestStopForSendWaitsForTheTurnToEnd(t *testing.T) {
	ow, ol, oa := StopSendWait, StopSendLook, StopSendAgain
	StopSendWait, StopSendLook, StopSendAgain = 400*time.Millisecond, 5*time.Millisecond, 60*time.Millisecond
	defer func() { StopSendWait, StopSendLook, StopSendAgain = ow, ol, oa }()
	const working = "✻ Onioning… (22s · ↓ 767 tokens)\n\n────\n❯ \n────"
	const idle = "✻ Sautéed for 2s · done 11:01 PM\n\n────\n❯ \n────"
	const unread = "some agent's own screen"
	for name, c := range map[string]struct {
		during, after string // the screen before the turn ends, and after
		status        string // what the host says after it ("" = it can't tell)
		stopsAt       int    // the Esc that stops it
		winds         time.Duration
		escs          int
		atLeast       time.Duration
	}{
		"it winds down":                 {during: working, after: idle, status: "idle", stopsAt: 1, winds: 40 * time.Millisecond, escs: 1, atLeast: 40 * time.Millisecond},
		"the host never hears of it":    {during: working, after: idle, status: "working", stopsAt: 1, winds: 40 * time.Millisecond, escs: 1, atLeast: 40 * time.Millisecond},
		"a menu took the first Esc":     {during: working, after: idle, status: "idle", stopsAt: 2, escs: 2, atLeast: 60 * time.Millisecond},
		"a screen that can't be read":   {during: unread, after: unread, status: "idle", stopsAt: 1, winds: 40 * time.Millisecond, escs: 1, atLeast: 40 * time.Millisecond},
		"it never stops: sent in time":  {during: working, after: idle, status: "working", stopsAt: 99, escs: 3, atLeast: 400 * time.Millisecond},
		"a host that can't tell either": {during: unread, after: unread, stopsAt: 1, escs: 1, atLeast: 400 * time.Millisecond},
	} {
		escs, stopped := 0, time.Time{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			ended := !stopped.IsZero() && time.Now().After(stopped)
			result := map[string]any{}
			switch body["method"] {
			case "pane.send_keys":
				if escs++; escs == c.stopsAt {
					stopped = time.Now().Add(c.winds)
				}
			case "pane.read":
				screen := c.during
				if ended {
					screen = c.after
				}
				result["read"] = map[string]any{"text": screen}
			case "pane.get":
				status := "working"
				if ended || c.status == "" {
					status = c.status
				}
				result["pane"] = map[string]any{"agent_status": status}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"result": result})
		}))
		start := time.Now()
		err := NewChatBackend("local", srv.URL).StopForSend(context.Background(), "p1")
		took := time.Since(start)
		srv.Close()
		if err != nil || escs != c.escs || took < c.atLeast {
			t.Errorf("%s: %d Escs (want %d) in %v (at least %v); err %v", name, escs, c.escs, took, c.atLeast, err)
		}
	}
	// An Esc that never reached the agent keeps the message in the box.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": "no such pane"}})
	}))
	defer srv.Close()
	if err := NewChatBackend("local", srv.URL).StopForSend(context.Background(), "p1"); err == nil {
		t.Error("a refused Esc was no error")
	}
}
