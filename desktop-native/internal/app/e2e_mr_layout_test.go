//go:build e2e

package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestE2EMobileRelayLayout: Remote Access leads with pairing — off and
// signed out (Sign in, Enable), then on with a paired phone (the QR beside
// the install and scan steps, the connection under it), the iPhone app's
// QR, and Advanced open; light and dark. A fake server answers the status.
func TestE2EMobileRelayLayout(t *testing.T) {
	var mu sync.Mutex
	status := map[string]any{"enabled": false, "serverUrl": "https://relay.alma.now", "hasToken": false, "state": "stopped", "autoDeviceName": "HQ"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/mobile-relay/status":
			_ = json.NewEncoder(w).Encode(status)
		case "/api/settings":
			_, _ = w.Write([]byte(`{}`))
		case "/api/mobile-relay/probe": // mr_probe.go: a far relay on 1.4.0
			_, _ = w.Write([]byte(`{"relay":{"host":"relay.example.com","ok":true,"dnsMs":31.2,"connectMs":186.4,"tlsMs":379.9,"firstByteMs":192.3,"totalMs":790.1,"status":200,"version":"1.4.0","edition":"node"},` +
				`"tunnel":{"state":"connected","rttMs":204.7},"phone":{"activeTunnels":1,"connectedNow":true},"checkedAt":1}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.SettingsView, 980, 740)
	tt.SetScale(2)
	a.Connect(srv.URL)
	defer a.Close()
	settle := func(d time.Duration) {
		end := time.Now().Add(d)
		for v := time.Duration(0); v < d || time.Now().Before(end); v += 8 * time.Millisecond {
			select {
			case fn := <-p.ch:
				fn()
			default:
			}
			if a.settingsTree == nil { // the fake has no settings socket
				a.settingsTree = map[string]any{}
			}
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
			time.Sleep(2 * time.Millisecond)
		}
	}
	a.sw.tab, a.settingsTab = "mobileRelay", "mobileRelay"
	st := pageState[mobileRelayState](&a.sw, "mobileRelay")
	setStatus := func(m map[string]any) {
		mu.Lock()
		status = m
		mu.Unlock()
		st.poll.kick()
		settle(800 * time.Millisecond)
	}
	for _, scheme := range []string{"light", "dark"} {
		tt.SetDark(scheme == "dark")
		a.themeSetting = scheme
		st.appQR, st.pairOpen = "", false
		delete(sAdvOpen, "mobileRelay")
		setStatus(map[string]any{"enabled": false, "serverUrl": "https://relay.alma.now", "hasToken": false, "state": "stopped", "autoDeviceName": "HQ"})
		if _, ok := tt.Find("Sign in with Google"); !ok {
			t.Errorf("%s off: no Sign in", scheme)
		}
		for _, s := range []string{"Use Alma from your phone", "Self-hosted relay", "Learn more", "Set up with Alma"} {
			if _, ok := tt.Find(s); !ok {
				t.Errorf("%s off: no %q", scheme, s)
			}
		}
		tt.Move(1, 1)
		shot(t, tt, scheme+"-mr-off")
		setStatus(map[string]any{"enabled": false, "serverUrl": "https://relay.alma.now", "hasToken": true, "accountEmail": "someone@example.com", "state": "stopped", "autoDeviceName": "HQ"})
		if _, ok := tt.Find("someone@example.com"); !ok {
			t.Errorf("%s off, signed in: no account", scheme)
		}
		shot(t, tt, scheme+"-mr-off-signed-in")

		seen := time.Now().Add(-40 * time.Minute).UnixMilli()
		setStatus(map[string]any{"enabled": true, "serverUrl": "https://relay.alma.now", "hasToken": true, "accountEmail": "someone@example.com",
			"state": "connected", "e2eEncryption": true, "autoDeviceName": "HQ",
			"pairingLink": "alma://connect?u=https%3A%2F%2Frelay.alma.now&k=4hkhciVxqZqxvLkhouES9u8abcdefghijklmnopqrstu&e2e=1",
			"phones": map[string]any{"connectedNow": false, "lastSeenAt": seen,
				"devices": []any{map[string]any{"id": "p1", "name": "iPhone", "appVersion": "1.69 (202612021014)", "lastSeenAt": seen}}}})
		if st.qrImg == nil {
			t.Fatalf("%s on: no QR", scheme)
		}
		for _, s := range []string{"Phones", "Pair a phone", "Connected · relay.alma.now", "Sign out", "Self-hosted relay", "Learn more", "Set up with Alma", "Continue projects on another computer"} {
			if _, ok := tt.Find(s); !ok {
				t.Errorf("%s on: no %q", scheme, s)
			}
		}
		if tt.HasText("Install Alma on your phone") {
			t.Errorf("%s on: the pairing code shows before it is asked for", scheme)
		}
		shot(t, tt, scheme+"-mr-on")
		if err := tt.Click("Pair a phone"); err != nil {
			t.Fatal(err)
		}
		settle(300 * time.Millisecond)
		if err := tt.Click("iPhone"); err != nil {
			t.Fatal(err)
		}
		settle(300 * time.Millisecond)
		if st.appQR != "ios" || st.appQRImg == nil {
			t.Errorf("%s: iPhone QR not shown (%q)", scheme, st.appQR)
		}
		tt.Move(1, 1)
		shot(t, tt, scheme+"-mr-app-qr")
		if err := tt.Click("Show the pairing code"); err != nil {
			t.Fatal(err)
		}
		tt.Scroll(600, 400, 0, 100000)
		settle(800 * time.Millisecond)
		if err := tt.Click("Advanced"); err != nil {
			t.Fatal(err)
		}
		if err := tt.Click("Continue projects on another computer"); err != nil {
			t.Fatal(err)
		}
		settle(400 * time.Millisecond)
		tt.Scroll(600, 400, 0, 100000)
		settle(1500 * time.Millisecond)
		if _, ok := tt.Find("Device name"); !ok {
			t.Errorf("%s: Advanced has no Device name", scheme)
		}
		shot(t, tt, scheme+"-mr-advanced")
		if err := tt.Click("Check connection"); err != nil {
			t.Fatal(err)
		}
		settle(600 * time.Millisecond)
		tt.Scroll(600, 400, 0, 100000)
		settle(400 * time.Millisecond)
		for _, s := range []string{"Relay server", "relay.example.com · 1.4.0", "205 ms", "Phone ↔ relay"} {
			if _, ok := tt.Find(s); !ok {
				t.Errorf("%s probe: no %q", scheme, s)
			}
		}
		tt.Move(1, 1)
		shot(t, tt, scheme+"-mr-probe")
		st.probe = nil
		tt.Scroll(600, 400, 0, -100000)
		delete(sAdvOpen, "handoff")
	}
}
