//go:build e2e

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
)

// A scheduled task moves from Settings → Scheduled Tasks into another
// conversation, picked by search (after T3Code #31379).
func TestE2EUx68CronMove(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	ctx := context.Background()
	c := api.NewClient(base)
	var ids []string
	for _, title := range []string{"Weekly notes", "Inbox triage", "Release checklist"} {
		th, err := c.CreateThread(ctx, map[string]any{"title": title})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, th.ID)
	}
	var job api.CronJob
	b, _ := json.Marshal(map[string]any{"name": "Morning summary", "scheduleType": "every", "schedule": "6h",
		"executionMode": "main", "payload": map[string]any{"threadId": ids[0], "systemEvent": "Summarize"}})
	resp, err := http.Post(base+"/api/cron/jobs", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	err = json.NewDecoder(resp.Body).Decode(&job)
	resp.Body.Close()
	if err != nil || job.ID == "" {
		t.Fatalf("create job: %v %+v", err, job)
	}
	defer c.CronDelete(ctx, job.ID)

	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	st := ui.NewTester(a.SettingsView, 980, 740)
	st.SetScale(2)
	a.Connect(base)
	defer a.Close()
	a.sw.tab, a.settingsTab = "cron", "cron"
	p.until(t, "threads", 20*time.Second, st, func() bool { return a.connected && a.threadsReady && len(a.threads) >= 3 })
	cs := pageState[cronState](&a.sw, "cron")
	p.until(t, "jobs", 10*time.Second, st, func() bool { return cs.loaded && len(cs.jobs) > 0 })
	st.Frame()
	shot(t, st, "ux68-cron-list")
	if err := st.Click("Morning summary"); err != nil { // the task opens on what is seldom done to it
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		st.Advance(16 * time.Millisecond)
		st.Frame()
	}
	if err := st.Click("Move to another chat"); err != nil {
		t.Fatalf("no Move button on a main-mode task: %v", err)
	}
	p.until(t, "dialog", 5*time.Second, st, func() bool { return cs.move.open })
	for i := 0; i < 30; i++ {
		st.Advance(16 * time.Millisecond)
		st.Frame()
	}
	shot(t, st, "ux68-cron-move")
	st.Type("release")
	st.Frame()
	if n := len(a.cronMoveTargets(ids[0], cs.moveQ)); n != 1 {
		t.Fatalf("search %q found %d", cs.moveQ, n)
	}
	shot(t, st, "ux68-cron-move-search")
	st.Key(0, ui.KeyEnter) // Return takes the first match
	p.until(t, "moved", 10*time.Second, st, func() bool {
		jobs, err := c.CronJobs(ctx)
		for _, j := range jobs {
			if err == nil && j.ID == job.ID && j.Payload.ThreadID == ids[2] && j.Payload.SystemEvent == "Summarize" {
				return true
			}
		}
		return false
	})
}
