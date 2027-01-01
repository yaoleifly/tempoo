//go:build e2e

package app

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// The origin catch-up 797048a0..23312a0f (n2): the personal agent's
// Telegram / Mac notification routing (3c5d82f4) and the hidden
// personalNudge rows (54a6d1fc), against the o4 server.

// n2Harness is the d6 test's setup: a fake model, a main conversation, both
// windows and a settle that pumps posted work on the testers' clocks.
type n2Harness struct {
	t      *testing.T
	base   string
	c      *api.Client
	a      *App
	st, mt *ui.Tester
	p      *pump
	main   string
}

func n2Setup(t *testing.T) *n2Harness {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	ctx := context.Background()
	llm := d6FakeLLM(t)
	prov := map[string]any{"id": "fake", "name": "Fake", "type": "custom", "apiKey": "x", "baseURL": llm,
		"enabled": true, "models": []string{"fake-1"}, "apiFormat": "openai-chat"}
	d6Req(t, http.MethodPost, base+"/api/providers", prov)
	d6Req(t, http.MethodPut, base+"/api/providers/fake", prov)
	d6Req(t, http.MethodPut, base+"/api/settings", map[string]any{"chat": map[string]any{"defaultModel": "fake:fake-1"},
		"onboarding": map[string]any{"dismissed": true, "permissionsDismissed": true}})
	c := api.NewClient(base)
	main, err := c.CreateThread(ctx, map[string]any{"title": "Main", "model": "fake:fake-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetPersonalMainThread(ctx, main.ID); err != nil {
		t.Fatal(err)
	}
	h := &n2Harness{t: t, base: base, c: c, p: &pump{ch: make(chan func(), 4096)}, main: main.ID}
	h.a = New()
	h.a.post = h.p.post
	h.st = ui.NewTester(h.a.SettingsView, 980, 740)
	h.st.SetScale(2)
	h.mt = ui.NewTester(h.a.View, 1280, 800)
	h.mt.SetScale(2)
	h.a.Connect(base)
	return h
}

func (h *n2Harness) settle(d time.Duration) {
	end := time.Now().Add(d)
	for v := time.Duration(0); v < d || time.Now().Before(end); v += 8 * time.Millisecond {
		for drained := false; !drained; {
			select {
			case fn := <-h.p.ch:
				fn()
			default:
				drained = true
			}
		}
		h.st.Advance(8 * time.Millisecond)
		h.mt.Advance(8 * time.Millisecond)
		h.st.Frame()
		h.mt.Frame()
		time.Sleep(2 * time.Millisecond)
	}
}

func (h *n2Harness) until(what string, d time.Duration, cond func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s", what)
		}
		h.settle(16 * time.Millisecond)
	}
}

func (h *n2Harness) shotBoth(tt *ui.Tester, name string, prep func()) {
	for _, scheme := range []string{"light", "dark"} {
		tt.SetDark(scheme == "dark")
		if prep != nil {
			prep()
		}
		h.settle(500 * time.Millisecond)
		shot(h.t, tt, scheme+"-"+name)
	}
	tt.SetDark(false)
}

// n2FakeNotificationDB puts an unreadable Notification Center database in
// the sandbox server's HOME, so its watcher meets EACCES as an app without
// Full Disk Access does: status needs_access, from the real server.
func n2FakeNotificationDB(t *testing.T, base string) {
	db := cvCrewTestDB(t, base) // <sandbox>/data/.../chat_threads.db
	i := strings.Index(db, "/data/")
	if i < 0 {
		t.Fatalf("no sandbox in %s", db)
	}
	dir := filepath.Join(db[:i], "Library", "Group Containers", "group.com.apple.usernoted", "db2")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "db")
	if err := os.WriteFile(f, []byte("x"), 0o000); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(f, 0o000)
}

func TestE2EN2PersonalRouting(t *testing.T) {
	h := n2Setup(t)
	defer h.a.Close()
	ctx := context.Background()
	n2FakeNotificationDB(t, h.base)
	a, st := h.a, h.st
	a.sw.tab, a.settingsTab = "personal", "personal"
	page := func() *d6State { return pageState[d6State](&a.sw, "personal") }
	overview := func() *api.D6PersonalOverview {
		ov, err := h.c.PersonalOverview(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return ov
	}
	h.until("connect + page", 20*time.Second, func() bool {
		return a.connected && a.settingsTree != nil && page().ov != nil && st.HasText("What background runs may do")
	})
	h.settle(400 * time.Millisecond)
	reveal := func(s string) ui.Rect {
		t.Helper()
		r, ok := st.Find(s)
		if !ok {
			t.Fatalf("no %q; texts %q", s, st.Texts())
		}
		if r.Y < 60 || r.Y+r.H > 660 {
			st.Scroll(600, 400, 0, r.Y-360)
			h.settle(300 * time.Millisecond)
			r, _ = st.Find(s)
		}
		return r
	}
	const tg = "Telegram messages"
	const mac = "Mac notifications"
	for _, s := range []string{tg, mac} {
		if !st.HasText(s) {
			t.Fatalf("page has no %q", s)
		}
	}
	// Order: email, Telegram, Mac notifications, autoHandle.
	re, _ := st.Find("New email")
	rt, _ := st.Find(tg)
	rm, _ := st.Find(mac)
	ra, _ := st.Find("Let these messages start work")
	if !(re.Y < rt.Y && rt.Y < rm.Y && rm.Y < ra.Y) {
		t.Fatalf("row order: email %v telegram %v mac %v auto %v", re.Y, rt.Y, rm.Y, ra.Y)
	}
	if st.HasText("Open System Settings") || st.HasText("Notifications from") {
		t.Fatal("the notification block shows while routing is off")
	}

	// Telegram: on by default; off and on again by its text.
	if !page().ov.Settings.Routing.Telegram {
		t.Fatal("telegram routing should default on")
	}
	for _, want := range []bool{false, true} {
		reveal(tg)
		if err := st.Click(tg); err != nil {
			t.Fatal(err)
		}
		h.until("telegram", 5*time.Second, func() bool { return page().ov.Settings.Routing.Telegram == want })
	}
	if ov := overview(); !ov.Settings.Routing.Telegram || !ov.Settings.Routing.Email || !ov.Settings.Routing.AutoHandle {
		t.Fatalf("server routing after telegram: %+v", ov.Settings.Routing)
	}

	// Mac notifications on: the save, then the check, shows needs_access at once.
	reveal(mac)
	if err := st.Click(mac); err != nil {
		t.Fatal(err)
	}
	h.until("needs_access", 10*time.Second, func() bool {
		n := page().ov.Notifications
		return page().ov.Settings.Routing.Notifications && n != nil && n.Status == "needs_access"
	})
	h.until("access notice", 3*time.Second, func() bool { return st.HasText("Open System Settings") && st.HasText("Check again") })
	if ov := overview(); !ov.Settings.Routing.Notifications || ov.Notifications == nil || ov.Notifications.Status != "needs_access" {
		t.Fatalf("server notifications: %+v %+v", ov.Settings.Routing, ov.Notifications)
	}
	// Check again: one more poll; still blocked.
	// A probe app on the client: the check's fresh overview has none.
	page().ov.Notifications.Apps = []api.N2NotificationApp{{BundleID: "probe", App: "probe"}}
	h.settle(200 * time.Millisecond)
	reveal("Check again")
	if err := st.Click("Check again"); err != nil {
		t.Fatal(err)
	}
	h.until("check again", 5*time.Second, func() bool {
		n := page().ov.Notifications
		return n != nil && n.Status == "needs_access" && len(n.Apps) == 0
	})
	if err := st.Click("Open System Settings"); err != nil { // headless: openExternal does nothing
		t.Fatal(err)
	}
	h.settle(200 * time.Millisecond)
	st.Move(1, 1)
	h.shotBoth(st, "s-n2-needs-access", func() { reveal(mac) })

	// A muted app that hasn't shown up yet is listed so it can be unmuted.
	d6Req(t, http.MethodPut, h.base+"/api/personal/settings", map[string]any{"routing": map[string]any{"mutedApps": []string{"com.example.muted"}}})
	page().ovStale = true
	h.until("muted row", 5*time.Second, func() bool {
		return st.HasText("Notifications from") && st.HasText("com.example.muted")
	})
	reveal("com.example.muted")
	if err := st.Click("com.example.muted"); err != nil {
		t.Fatal(err)
	}
	h.until("unmuted", 5*time.Second, func() bool { return len(page().ov.Settings.Routing.MutedApps) == 0 })
	if m := overview().Settings.Routing.MutedApps; len(m) != 0 {
		t.Fatalf("server muted %v", m)
	}
	h.until("row gone", 3*time.Second, func() bool { return !st.HasText("com.example.muted") })

	// Apps seen (injected: the sandbox has no Notification Center): mute
	// Slack through its switch, then the error line.
	// A refetch still in flight (the unmute's) can replace the overview, so
	// inject until the page shows it and no fetch is pending.
	inject := func() {
		page().ov.Notifications = &api.N2NotificationInfo{Status: "ok", Apps: []api.N2NotificationApp{
			{BundleID: "com.tinyspeck.slackmacgap", App: "Slack", Count: 12},
			{BundleID: "com.apple.MobileSMS", App: "Messages", Count: 3},
		}}
	}
	h.until("the injected apps", 5*time.Second, func() bool {
		if page().ovIn || page().ov.Notifications == nil || page().ov.Notifications.Status != "ok" {
			inject()
			return false
		}
		return st.HasText("Messages") && !st.HasText("Open System Settings")
	})
	h.settle(300 * time.Millisecond)
	if st.HasText("Open System Settings") {
		t.Fatal("the access notice stays with status ok")
	}
	r := reveal("Slack")
	if !st.HasText("12") || !st.HasText("Messages") {
		t.Fatalf("app rows: %q", st.Texts())
	}
	st.Move(1, 1)
	h.shotBoth(st, "s-n2-apps", func() { reveal(mac) })
	// The Switch right after the count (gap-3, then the w-8 switch).
	_ = r
	cnt, ok := st.Find("12")
	if !ok {
		t.Fatal("no count")
	}
	st.ClickAt(cnt.X+cnt.W+9.75+13, cnt.Y+cnt.H/2)
	h.until("slack muted", 5*time.Second, func() bool {
		return slices.Contains(page().ov.Settings.Routing.MutedApps, "com.tinyspeck.slackmacgap")
	})
	if m := overview().Settings.Routing.MutedApps; !slices.Contains(m, "com.tinyspeck.slackmacgap") {
		t.Fatalf("server muted %v", m)
	}
	h.until("the error line", 5*time.Second, func() bool {
		if page().ovIn || page().ov.Notifications == nil || page().ov.Notifications.Status != "error" {
			page().ov.Notifications = &api.N2NotificationInfo{Status: "error"}
			return false
		}
		return st.HasText("Alma couldn’t read notifications. It will keep trying.")
	})
	if !st.HasText("com.tinyspeck.slackmacgap") {
		t.Fatal("the muted app should stay listed by bundle id")
	}
	h.shotBoth(st, "s-n2-error", func() { reveal(mac) })

	// Off again: the block folds away.
	reveal(mac)
	if err := st.Click(mac); err != nil {
		t.Fatal(err)
	}
	h.until("notifications off", 5*time.Second, func() bool { return !page().ov.Settings.Routing.Notifications })
	h.settle(300 * time.Millisecond)
	if st.HasText("Notifications from") || st.HasText("Alma couldn’t read notifications. It will keep trying.") {
		t.Fatal("the notification block stays while routing is off")
	}
}

// TestE2EN2PersonalNudge: the personal agent's promise-keeping follow-up
// (metadata.personalNudge on a user row) is never drawn; the turns around it are.
func TestE2EN2PersonalNudge(t *testing.T) {
	h := n2Setup(t)
	defer h.a.Close()
	db := cvCrewTestDB(t, h.base)
	inject := func(role, text string) {
		d6Req(t, http.MethodPost, h.base+"/api/threads/"+h.main+"/inject-test-message",
			map[string]any{"role": role, "parts": []any{map[string]any{"type": "text", "text": text}}})
	}
	inject("user", "Can you look into the flight prices?")
	inject("assistant", "Sure, I'll check them now.")
	inject("user", "NUDGE: you said you would do it; do it now.")
	inject("assistant", "Cheapest is 420 on Friday.")
	q := `UPDATE chat_messages SET metadata = json_set(COALESCE(metadata,'{}'), '$.personalNudge', json('true')) WHERE thread_id = '` + h.main + `' AND message LIKE '%NUDGE:%';`
	if out, err := exec.Command("sqlite3", "-cmd", ".timeout 5000", db, q).CombinedOutput(); err != nil {
		t.Fatalf("seed: %v\n%s", err, out)
	}
	a, mt := h.a, h.mt
	h.until("connect", 20*time.Second, func() bool { return a.connected })
	a.openThread(h.main)
	h.until("thread", 20*time.Second, func() bool { return mt.HasText("Cheapest is 420 on Friday.") })
	h.settle(500 * time.Millisecond)
	for _, s := range []string{"Can you look into the flight prices?", "Sure, I'll check them now.", "Cheapest is 420 on Friday."} {
		if !mt.HasText(s) {
			t.Fatalf("no %q", s)
		}
	}
	for _, s := range mt.Texts() {
		if strings.Contains(s, "NUDGE") {
			t.Fatalf("the nudge row is drawn: %q", s)
		}
	}
	mt.Move(640, 20)
	h.shotBoth(mt, "n2-nudge-hidden", nil)
}
