package providers

import (
	"io"
	"net/http"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const openCodeGoUsageAnswer = `{"usage":{
"rolling":{"status":"ok","percent":11,"resetsAt":"2026-12-26T21:12:37.000Z"},
"weekly":{"status":"ok","percent":33,"resetsAt":"2026-12-28T00:00:00.000Z"},
"monthly":{"status":"ok","percent":16,"resetsAt":"2027-01-24T17:24:08.000Z"}}}`

func TestOpenCodeGoQuotaCards(t *testing.T) {
	r := newRig(t)
	var asked []*http.Request
	r.up.handle = func(w http.ResponseWriter, req *http.Request) {
		asked = append(asked, req)
		io.WriteString(w, openCodeGoUsageAnswer)
	}
	r.insert(t, map[string]any{"id": "ocg", "name": "OpenCode Go", "type": "opencode-go", "apiKey": "sk-ocg-1", "baseURL": r.url + "/"})
	r.insert(t, map[string]any{"id": "other", "type": "openai", "apiKey": "sk-other", "baseURL": r.url})
	cards, ok := r.svc.OpenCodeGoQuotaCards(t.Context(), false)
	if !ok || len(cards) != 1 {
		t.Fatalf("ok %v, %d cards", ok, len(cards))
	}
	want := `{"provider":"opencode-go","name":"OpenCode Go","windows":[` +
		`{"name":"5 hours","used":11,"resetsAt":"2026-12-26T21:12:37.000Z"},` +
		`{"name":"Weekly","used":33,"resetsAt":"2026-12-28T00:00:00.000Z"},` +
		`{"name":"Monthly","used":16,"resetsAt":"2027-01-24T17:24:08.000Z"}]}`
	if got := jsonx.MarshalString(cards[0]); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if len(asked) != 1 || asked[0].URL.Path != "/usage" || asked[0].Header.Get("Authorization") != "Bearer sk-ocg-1" {
		t.Fatalf("asked %+v", asked)
	}

	// A failed usage read keeps what was known.
	r.up.handle = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }
	if cards, ok = r.svc.OpenCodeGoQuotaCards(t.Context(), false); ok || len(cards) != 0 {
		t.Fatalf("failed read: ok %v, %d cards", ok, len(cards))
	}

	// A refused key and an address without the endpoint do not hide the plan
	// that answers.
	for _, status := range []int{401, 403, 404} {
		r.up.handle = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }
		if cards, ok = r.svc.OpenCodeGoQuotaCards(t.Context(), false); !ok || len(cards) != 0 {
			t.Fatalf("%d: ok %v, %d cards", status, ok, len(cards))
		}
	}
	r.insert(t, map[string]any{"id": "ocg2", "name": "Old plan", "type": "opencode-go", "apiKey": "sk-ocg-2", "baseURL": r.url})
	r.up.handle = func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer sk-ocg-1" {
			w.WriteHeader(401)
			return
		}
		io.WriteString(w, openCodeGoUsageAnswer)
	}
	if cards, ok = r.svc.OpenCodeGoQuotaCards(t.Context(), false); !ok || len(cards) != 1 {
		t.Fatalf("one refused key: ok %v, %d cards", ok, len(cards))
	}
}
