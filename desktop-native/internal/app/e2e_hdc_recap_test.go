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
)

// A herdr chat's recaps: read (GET) while the agent works, asked for
// (POST) once it is not at work, drawn with the recap card right after the
// item each is anchored to; of two after one item only the newest, none
// for an item not loaded, and a chat is asked at most once a minute.
func TestE2EHdcRecap(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{} // "GET p1", "POST p2"
	hdcE2EMux = func(mux *http.ServeMux) {
		mux.HandleFunc("/api/herdr/recap", func(rw http.ResponseWriter, r *http.Request) {
			pane := r.URL.Query().Get("pane")
			if r.Method == http.MethodPost {
				var body struct {
					Pane string `json:"pane_id"`
				}
				json.NewDecoder(r.Body).Decode(&body)
				pane = body.Pane
			}
			mu.Lock()
			calls[r.Method+" "+pane]++
			mu.Unlock()
			rw.Header().Set("Content-Type", "application/json")
			switch pane {
			case "p1":
				json.NewEncoder(rw).Encode(map[string]any{"session_id": "s1", "recaps": []any{
					map[string]any{"id": "r0", "text": "Looking for why the sidebar flickers after a stream ends.", "time": "2026-11-02T10:00:01Z", "after": "u1"},
				}})
			case "p2":
				json.NewEncoder(rw).Encode(map[string]any{"session_id": "s2", "made": true, "recaps": []any{
					map[string]any{"id": "r1", "text": "An older recap of this test.", "time": "2026-11-02T11:00:00Z", "after": "u1"},
					map[string]any{"id": "r2", "text": "Writing a test for the reset broadcast in Chat.test.tsx.", "ask": "Cover the reset broadcast with a test, so a finished turn is never mistaken for one", "time": "2026-11-02T11:30:00Z", "after": "u1"},
					map[string]any{"id": "r3", "text": "A recap of something not loaded.", "time": "2026-11-02T11:40:00Z", "after": "gone"},
				}})
			default:
				rw.WriteHeader(http.StatusNotFound)
			}
		})
	}
	t.Cleanup(func() { hdcE2EMux = nil })
	count := func(k string) int {
		mu.Lock()
		defer mu.Unlock()
		return calls[k]
	}
	e := hdcE2ESetup(t, false)
	tt := e.tt
	tt.Frame()

	// between: the recap is drawn below the item it follows and above the next.
	between := func(t *testing.T, above, recap, below string) {
		t.Helper()
		// below is the start of a text drawn in runs: the run it starts.
		var rb []ui.Rect
		for _, x := range tt.Texts() {
			if strings.HasPrefix(x, below) {
				rb = tt.FindAll(x)
				break
			}
		}
		ra, rr := tt.FindAll(above), tt.FindAll(recap)
		if len(ra) == 0 || len(rr) != 1 || len(rb) == 0 {
			t.Fatalf("above %d, recap %d, below %d; texts: %s", len(ra), len(rr), len(rb), strings.Join(tt.Texts(), " | "))
		}
		if !(ra[0].Y < rr[0].Y && rr[0].Y < rb[0].Y) {
			t.Fatalf("order: above %v, recap %v, below %v", ra[0], rr[0], rb[0])
		}
	}

	// p1's agent is at work: the recaps made already are read, none asked for.
	e.until(t, "p1's recap", func() bool { return tt.HasText("Looking for why the sidebar flickers after a stream ends.") })
	if n := count("POST p1"); n != 0 {
		t.Fatalf("POST p1 while working: %d", n)
	}
	if n := count("GET p1"); n != 1 {
		t.Fatalf("GET p1: %d", n)
	}
	between(t, "Why does the sidebar flicker when a thread finishes streaming? Please find the cause and fix it.",
		"Looking for why the sidebar flickers after a stream ends.", "Found it. The ")

	if strings.Contains(strings.Join(tt.Texts(), " "), "Original request") {
		t.Fatal("a recap without an ask shows the line")
	}

	// p2's agent is idle: a recap is asked for.
	e.cur = "p2"
	tt.Frame()
	e.until(t, "p2's recap", func() bool { return tt.HasText("Writing a test for the reset broadcast in Chat.test.tsx.") })
	e.idle(500 * time.Millisecond)
	if n := count("POST p2"); n != 1 {
		t.Fatalf("POST p2: %d", n)
	}
	if tt.HasText("An older recap of this test.") || tt.HasText("A recap of something not loaded.") {
		t.Fatalf("an old or unanchored recap shown: %s", strings.Join(tt.Texts(), " | "))
	}
	if !tt.HasText("Recap") {
		t.Fatal("the card's label is missing")
	}
	// What the user first asked, above the recap itself.
	between(t, "Recap", "Original request: Cover the reset broadcast with a test, so a finished turn is never mistaken for one", "Writing a test")
	between(t, "Add a test for the reset broadcast.", "Writing a test for the reset broadcast in Chat.test.tsx.", "Added ")
	shot(t, tt, "hdc-recap")

	// Back and forth within the minute: p2 is not asked again.
	e.cur = "p1"
	tt.Frame()
	e.idle(300 * time.Millisecond)
	e.cur = "p2"
	tt.Frame()
	e.idle(500 * time.Millisecond)
	if n := count("POST p2"); n != 1 {
		t.Fatalf("POST p2 again within a minute: %d", n)
	}
	if !tt.HasText("Writing a test for the reset broadcast in Chat.test.tsx.") {
		t.Fatal("p2's recap is gone after switching back")
	}
}
