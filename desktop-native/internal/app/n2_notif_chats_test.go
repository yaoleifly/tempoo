package app

import (
	"bytes"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// An app's chats open under its row and each has its own switch; a chat
// switched off stays listed after a restart so it can be switched back
// (Discord: tangcuyu).
func TestN2NotifChatSwitches(t *testing.T) {
	prevLang := i18n.Language()
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage(prevLang) })
	prevGOOS := n2PersonalGOOS
	n2PersonalGOOS = "linux"
	t.Cleanup(func() { n2PersonalGOOS = prevGOOS })

	var mu sync.Mutex
	var saved []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == "/api/personal/settings" {
			b, _ := io.ReadAll(r.Body)
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			mu.Lock()
			saved = append(saved, m)
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	a := New()
	a.client = api.NewClient(srv.URL)
	ov := &api.D6PersonalOverview{
		Settings: api.D6PersonalSettings{Routing: api.D6Routing{
			Notifications: true,
			MutedChats:    []string{"org.telegram.desktop:old group"},
		}},
		Notifications: &api.N2NotificationInfo{Status: "ok", Platform: "linux", Apps: []api.N2NotificationApp{
			{BundleID: "org.telegram.desktop", App: "Telegram", Count: 6, Chats: []api.N2NotificationChat{{Name: "闲聊群", Count: 4}, {Name: "Boss", Count: 2}}},
			{BundleID: "slack", App: "Slack", Count: 1},
		}},
	}
	st := &d6State{ov: ov}
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(640).Padding(sgListItemPad).Gap(sgStackY).Children(func() {
			a.n2PersonalRouting(c, p, st, st.ov)
			a.n2PersonalNotifApps(c, p, st, st.ov)
		})
	}, 680, 700)
	tt.Frame()
	if tt.HasText("闲聊群") {
		t.Fatal("chats show before the app is opened")
	}
	if err := tt.Click("Telegram"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	for _, want := range []string{"闲聊群", "Boss", "old group", "4"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q: %q", want, tt.Texts())
		}
	}
	if dir := os.Getenv("ALMA_SHOTS"); dir != "" {
		var b bytes.Buffer
		_ = png.Encode(&b, tt.Image())
		_ = os.WriteFile(filepath.Join(dir, "notif-chats.png"), b.Bytes(), 0o644)
	}
	mu.Lock()
	n := len(saved)
	mu.Unlock()
	if n != 0 {
		t.Fatal("opening the chats saved something (it should not mute Telegram)")
	}
	if err := tt.Click("闲聊群"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		n = len(saved)
		mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(saved) != 1 {
		t.Fatalf("saves = %v", saved)
	}
	r, _ := saved[0]["routing"].(map[string]any)
	var got []string
	for _, x := range r["mutedChats"].([]any) {
		got = append(got, x.(string))
	}
	if !slices.Equal(got, []string{"org.telegram.desktop:old group", "org.telegram.desktop:闲聊群"}) {
		t.Fatalf("mutedChats = %v", got)
	}
	if m, _ := r["mutedApps"].([]any); len(m) != 0 {
		t.Fatalf("mutedApps = %v", m)
	}
}

// With nothing seen yet the list says when apps appear, instead of an empty
// space that reads as broken (Discord: tangcuyu).
func TestN2NotifAppsEmptyLine(t *testing.T) {
	prevLang := i18n.Language()
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage(prevLang) })
	prevGOOS := n2PersonalGOOS
	n2PersonalGOOS = "linux"
	t.Cleanup(func() { n2PersonalGOOS = prevGOOS })

	a := New()
	ov := &api.D6PersonalOverview{
		Settings:      api.D6PersonalSettings{Routing: api.D6Routing{Notifications: true}},
		Notifications: &api.N2NotificationInfo{Status: "ok", Platform: "linux"},
	}
	st := &d6State{ov: ov}
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(640).Padding(sgListItemPad).Gap(sgStackY).Children(func() {
			a.n2PersonalRouting(c, p, st, st.ov)
			a.n2PersonalNotifApps(c, p, st, st.ov)
		})
	}, 680, 700)
	tt.Frame()
	if !tt.HasText("Apps show up here after their first notification.") {
		t.Fatalf("no empty line: %q", tt.Texts())
	}
	ov.Notifications.Apps = []api.N2NotificationApp{{BundleID: "slack", App: "Slack", Count: 1}}
	tt.Frame()
	if tt.HasText("Apps show up here after their first notification.") || !tt.HasText("Slack") {
		t.Fatalf("with an app: %q", tt.Texts())
	}
}
