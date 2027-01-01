package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// Settings → Scheduled Tasks lists the jobs, and Run now, the switch and
// Delete reach the server.
func TestUx25CronPage(t *testing.T) {
	fxWithLang(t, "en") // restored after: a leaked language breaks later tests
	var mu sync.Mutex
	var hits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits = append(hits, r.Method+" "+r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/api/cron/jobs/j1/runs" {
			w.Write([]byte(`[{"id":"r2","jobId":"j1","startedAt":"2026-11-14T09:00:00Z","completedAt":"2026-11-14T09:02:05Z","result":null,"error":"model timed out"},
{"id":"r1","jobId":"j1","startedAt":"2026-11-14T08:00:00Z","completedAt":"2026-11-14T08:00:08Z","result":"Three new mails.\nmore","error":null}]`))
			return
		}
		if r.Method == "GET" && r.URL.Path == "/api/cron/jobs" {
			w.Write([]byte(`[
{"id":"j1","name":"Inbox digest","scheduleType":"every","schedule":"30m","payload":{"threadId":"t9"},"enabled":true,"nextRunAt":"2999-01-01T00:00:00Z","lastRunAt":null,"lastRunResult":null,"runCount":2},
{"id":"j2","name":"Old style","scheduleType":"every","schedule":{"every":"1h"},"enabled":false,"lastRunAt":"2026-11-14T08:00:00.000Z","lastRunResult":"Done.\nmore","runCount":3}]`))
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	a := New()
	a.client = api.NewClient(srv.URL)
	a.settingsTree = map[string]any{}
	a.showSettings("cron", "")
	tt := ui.NewTester(a.SettingsView, 1000, 2000)
	frames := func() {
		for i := 0; i < 30; i++ {
			time.Sleep(5 * time.Millisecond)
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	for _, s := range []string{"Inbox digest", "Old style", "Every hour", "Next run in", " ago"} {
		if !tt.HasText(s) && !strings.Contains(strings.Join(tt.Texts(), "|"), s) {
			t.Fatalf("no %q: %q", s, tt.Texts())
		}
	}
	if err := tt.Click("Run now"); err != nil {
		t.Fatal(err)
	}
	rs := tt.FindAll("Inbox digest") // the title, then the switch it labels
	if len(rs) < 2 {
		t.Fatalf("no switch: %v", rs)
	}
	r := rs[len(rs)-1]
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	frames()
	if err := tt.Click("Recent runs"); err != nil {
		t.Fatal(err)
	}
	frames()
	for _, s := range []string{"model timed out", "Three new mails.", "2m 5s"} {
		if !strings.Contains(strings.Join(tt.Texts(), "|"), s) {
			t.Fatalf("no run %q: %q", s, tt.Texts())
		}
	}
	if err := tt.Click("Open chat"); err != nil {
		t.Fatal(err)
	}
	frames()
	if a.cvRoute() != "t9" {
		t.Errorf("Open chat went to %q", a.current)
	}
	mu.Lock()
	got := strings.Join(hits, "\n")
	mu.Unlock()
	for _, want := range []string{"POST /api/cron/jobs/j1/run", "POST /api/cron/jobs/j1/toggle"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in\n%s", want, got)
		}
	}
}

func TestUx25CronEmpty(t *testing.T) {
	fxWithLang(t, "en") // restored after: a leaked language breaks later tests
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/cron/jobs" {
			w.Write([]byte(`[]`))
			return
		}
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	a := New()
	a.client = api.NewClient(srv.URL)
	a.settingsTree = map[string]any{}
	a.showSettings("cron", "")
	tt := ui.NewTester(a.SettingsView, 1000, 2000)
	for i := 0; i < 30; i++ {
		time.Sleep(5 * time.Millisecond)
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
	if !tt.HasText("No scheduled tasks") {
		t.Fatalf("no empty state: %q", tt.Texts())
	}
}
