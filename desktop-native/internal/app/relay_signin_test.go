package app

import (
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// relaySignInRig is a window whose notifications are counted, on a store
// of its own.
func relaySignInRig(t *testing.T) (*App, *[]string) {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	use, show, chime := hdnUseSystem, hdnShow, qwNtChime
	delay := localWriteDelay
	localWriteDelay = 0
	qwNt = qwNtManager{}
	var told []string
	ch := make(chan string, 8)
	hdnUseSystem = func() bool { return true }
	qwNtChime = func() {}
	hdnShow = func(o mygo.NotificationOptions, _ func(), _ func(string)) error { ch <- o.Title; return nil }
	t.Cleanup(func() {
		hdnUseSystem, hdnShow, qwNtChime, localWriteDelay = use, show, chime, delay
		qwNt = qwNtManager{}
	})
	a, _ := liveApp()
	a.connected = true
	go func() {
		for s := range ch {
			a.update(func() { told = append(told, s) })
		}
	}()
	return a, &told
}

func relaySignInEvent(a *App, in map[string]any) {
	b, _ := json.Marshal(in)
	a.syncSettingsEvent(a.client, api.Event{Type: "relay_sign_in", Data: b})
}

func relaySignInSettle(tt *ui.Tester) {
	for i := 0; i < 30; i++ {
		time.Sleep(2 * time.Millisecond)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
}

// TestRelaySignInNotice: an expired sign-in the server could not renew
// shows in the main window and is notified once, however often the server
// says it; closing it lasts across a restart; signing in takes it away.
func TestRelaySignInNotice(t *testing.T) {
	a, told := relaySignInRig(t)
	tt := ui.NewTester(a.View, 1200, 800)
	expired := map[string]any{"state": "expired", "expiresAt": 1798380360000, "reason": "expired_too_long", "needsSignIn": true}
	const title = "Remote access sign-in expired"

	relaySignInEvent(a, map[string]any{"state": "renewing", "expiresAt": 1798380360000, "reason": nil, "needsSignIn": false})
	relaySignInSettle(tt)
	if tt.HasText(title) || len(*told) != 0 {
		t.Fatalf("spoke up while the server was renewing: %v", *told)
	}
	for range 3 {
		relaySignInEvent(a, expired)
		relaySignInSettle(tt)
	}
	if !tt.HasText(title) || !tt.HasText("Sign in again") {
		t.Fatalf("no notice: %v", tt.Texts())
	}
	if len(*told) != 1 || (*told)[0] != title {
		t.Fatalf("notified %q, want it once", *told)
	}

	// The connection to the server is away: Reconnecting… has the place.
	a.connected = false
	relaySignInSettle(tt)
	if tt.HasText(title) {
		t.Fatal("two pills in one place")
	}
	a.connected = true

	// Closed by hand: gone, also after a restart, until the state changes.
	relaySignInSettle(tt)
	if err := tt.Click("Close"); err != nil {
		t.Fatal(err)
	}
	relaySignInSettle(tt)
	if tt.HasText(title) {
		t.Fatal("closed, yet it stays")
	}
	b, _ := liveApp()
	b.connected = true
	qwNt = qwNtManager{}
	tb := ui.NewTester(b.View, 1200, 800)
	relaySignInEvent(b, expired)
	relaySignInSettle(tb)
	if tb.HasText(title) || len(*told) != 1 {
		t.Fatalf("back after a restart (notified %d times)", len(*told))
	}

	// Another token that ran out is news.
	later := map[string]any{"state": "expired", "expiresAt": 1803650400000, "reason": "expired_too_long", "needsSignIn": true}
	relaySignInEvent(a, later)
	relaySignInSettle(tt)
	if !tt.HasText(title) || len(*told) != 2 {
		t.Fatalf("a second token's end went unsaid (notified %d times)", len(*told))
	}
	relaySignInEvent(a, map[string]any{"state": "ok", "expiresAt": 1808834400000, "reason": nil, "needsSignIn": false})
	relaySignInSettle(tt)
	if tt.HasText(title) {
		t.Fatal("signed in, yet the notice stays")
	}
}

// TestRelaySignInButton: the notice's button starts the sign-in on the
// server, without a stop in Settings.
func TestRelaySignInButton(t *testing.T) {
	a, _ := relaySignInRig(t)
	asked := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/mobile-relay/") {
			asked <- r.Method + " " + r.URL.Path
		}
		switch r.URL.Path {
		case "/api/mobile-relay/sign-in":
			w.Write([]byte(`{"state":"expired","expiresAt":1798380360000,"reason":"account_not_found","needsSignIn":true}`))
		case "/api/mobile-relay/connect-account":
			w.Write([]byte(`{"url":"https://community.example/connect-desktop"}`))
		default:
			w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	a.client = api.NewClient(srv.URL)
	tt := ui.NewTester(a.View, 1200, 800)
	a.relaySignInFetch(a.client)
	if got := <-asked; got != "GET /api/mobile-relay/sign-in" {
		t.Fatal(got)
	}
	time.Sleep(50 * time.Millisecond)
	relaySignInSettle(tt)
	if err := tt.Click("Sign in again"); err != nil {
		t.Fatal(err)
	}
	relaySignInSettle(tt)
	select {
	case got := <-asked:
		if got != "POST /api/mobile-relay/connect-account" {
			t.Fatal(got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the button started nothing")
	}
}

// TestRelaySignInSaidAgain: a key that names no end can be refused, put
// right and refused again; a week later it is news.
func TestRelaySignInSaidAgain(t *testing.T) {
	relaySignInRig(t)
	in := api.MobileRelaySignIn{State: "refused", Reason: "relay_key", NeedsSignIn: true}
	now := time.Now()
	relaySignInSay(relaySignInNotifiedKey, in, now)
	if !relaySignInSaid(relaySignInNotifiedKey, in, now.Add(24*time.Hour)) {
		t.Fatal("said twice in a day")
	}
	if relaySignInSaid(relaySignInNotifiedKey, in, now.Add(8*24*time.Hour)) {
		t.Fatal("silent for ever")
	}
}

// TestRelaySignInShots writes the notice's states over the whole window
// into $ALMA_RELAYIN_SHOTS.
func TestRelaySignInShots(t *testing.T) {
	dir := os.Getenv("ALMA_RELAYIN_SHOTS")
	prev := i18n.Language()
	defer i18n.SetLanguage(prev)
	soon := time.Date(2027, 1, 9, 12, 0, 0, 0, time.Local).UnixMilli()
	for _, s := range []struct {
		name, lang, want string
		w, h             int
		dark             bool
		in               map[string]any
	}{
		{"expired-zh", "zh", "远程访问的登录已过期", 1200, 800, false, map[string]any{"state": "expired", "expiresAt": 1, "reason": "account_not_found", "needsSignIn": true}},
		{"expired-zh-dark", "zh", "远程访问的登录已过期", 1200, 800, true, map[string]any{"state": "expired", "expiresAt": 2, "reason": "account_not_found", "needsSignIn": true}},
		{"expiring-en", "en", "Remote access sign-in ends Jan 9", 1200, 800, false, map[string]any{"state": "expiring", "expiresAt": soon, "reason": "account_banned", "needsSignIn": true}},
		{"key-ja-narrow", "ja", "リレーがこのコンピュータのキーを拒否しました", 760, 640, false, map[string]any{"state": "refused", "expiresAt": nil, "reason": "relay_key", "needsSignIn": true}},
	} {
		a, _ := relaySignInRig(t)
		a.handleEvent(ev("message_added", mustMsg("u1", "user", "Is the build green?", 0)))
		a.handleEvent(ev("message_added", mustMsg("a1", "assistant", "It is: all four platforms built and the tests pass.", 1)))
		i18n.SetLanguage(s.lang)
		tt := ui.NewTester(a.View, s.w, s.h)
		tt.SetScale(2)
		tt.SetDark(s.dark)
		relaySignInEvent(a, s.in)
		relaySignInSettle(tt)
		if !tt.HasText(s.want) {
			t.Fatalf("%s: no %q in %v", s.name, s.want, tt.Texts())
		}
		if dir == "" {
			continue
		}
		f, err := os.Create(filepath.Join(dir, s.name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(f, tt.Image())
		f.Close()
	}
}
