package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The screen's "…" menu blacks out that computer's own monitors and brings
// them back, and keeps the choice for that computer alone (Discord: rgg).
func TestHdtRemotePrivacySwitch(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	defer i18n.SetLanguage(i18n.Language())
	i18n.SetLanguage("en")
	asked := make(chan bool, 8)
	says := make(chan string, 8)
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/screen", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		say := func(state string) {
			msg := map[string]any{"type": "status", "bound": true, "width": 320, "height": 200}
			if state != "" {
				msg["privacyScreen"] = state
			}
			b, _ := json.Marshal(msg)
			_ = c.Write(context.Background(), websocket.MessageText, b)
		}
		say("")
		go func() {
			for {
				select {
				case s := <-says:
					say(s)
				case <-r.Context().Done():
					return
				}
			}
		}()
		for {
			_, data, err := c.Read(r.Context())
			if err != nil {
				return
			}
			var msg map[string]any
			if json.Unmarshal(data, &msg) == nil && msg["type"] == "privacy_screen" {
				on := msg["on"] == true
				asked <- on
				says <- map[bool]string{true: "on", false: "off"}[on]
			}
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	live := herdr.NewScreenLive(&herdr.Backend{HostID: "win", Base: srv.URL}, func() {}, func(string) {})
	defer live.Close()
	until := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s: %+v", what, live.State())
			}
		}
	}
	until("the screen", func() bool { return live.State().Phase == herdr.ScreenLivePhase })

	a := &App{}
	st := &hdtRemoteState{live: live}
	pane := &hdtPane{HostID: "win", HostName: "win"}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Children(func() { a.hdtRemoteMenuButton(c, a.palette(c), pane, st, live.State()) })
	}, 300, 200)
	const item = "Privacy Screen"
	choose := func(want string) {
		t.Helper()
		tt.Frame()
		if err := tt.Click("Screen options"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if err := tt.ChooseMenuItem(want); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	heard := func(want bool) {
		t.Helper()
		select {
		case got := <-asked:
			if got != want {
				t.Fatalf("the computer was asked for %v, want %v", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("the computer never heard of %v", want)
		}
		until("its answer", func() bool { return live.State().Privacy == map[bool]string{true: "on", false: "off"}[want] })
	}

	// A computer whose Alma doesn't know about it has no such line.
	tt.Frame()
	if err := tt.Click("Screen options"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem(item); err == nil {
		t.Fatal("offered for a computer that never said it can")
	}

	says <- "off"
	until("the computer to say it can", func() bool { return live.State().Privacy == "off" })
	choose(item)
	heard(true)
	if !artPrefBool(hdtRemotePrivacyPref+"win", false) || artPrefBool(hdtRemotePrivacyPref+"other", false) {
		t.Fatal("the choice isn't kept for that computer alone")
	}
	choose(item)
	heard(false)
	if artPrefBool(hdtRemotePrivacyPref+"win", true) {
		t.Fatal("turned off, and still kept as on")
	}

	// Lifted at the computer: one more click puts it back up.
	choose(item)
	heard(true)
	says <- "dismissed"
	until("the lift", func() bool { return live.State().Privacy == "dismissed" })
	choose(item)
	heard(true)

	// It can't: the choice can still be turned off.
	says <- "unsupported"
	until("the refusal", func() bool { return live.State().Privacy == "unsupported" })
	choose(item)
	if artPrefBool(hdtRemotePrivacyPref+"win", true) {
		t.Fatal("a computer that can't keeps the choice on for good")
	}
}
