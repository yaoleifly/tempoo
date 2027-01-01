package app

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// Remote access through its states: signed out, on with nothing paired yet,
// with a phone (whose pairing code stays away until it is asked for), taken
// over by another computer, and refused by the relay.
func TestRemoteAccessStates(t *testing.T) {
	var mu sync.Mutex
	status := map[string]any{}
	sh := newSettingsHarnessWith(t, "mobileRelay", 1100, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/mobile-relay/status" {
			return false
		}
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(status)
		return true
	})
	st := pageState[mobileRelayState](&sh.a.sw, "mobileRelay")
	has := func(where string, texts ...string) {
		t.Helper()
		for _, s := range texts {
			if !sh.tt.HasText(s) {
				t.Errorf("%s: no %q in %q", where, s, sh.tt.Texts())
			}
		}
	}
	hasNot := func(where string, texts ...string) {
		t.Helper()
		for _, s := range texts {
			if sh.tt.HasText(s) {
				t.Errorf("%s: %q shows", where, s)
			}
		}
	}
	base := func(more map[string]any) map[string]any {
		m := map[string]any{"enabled": true, "serverUrl": "https://relay.alma.now", "hasToken": true, "accountEmail": "someone@example.com",
			"state": "connected", "e2eEncryption": true, "autoDeviceName": "Studio",
			"pairingLink": "alma://connect?u=https%3A%2F%2Frelay.alma.now&k=4hkhciVxqZqxvLkhouES9u8abcdefghijklmnopqrstu&e2e=1"}
		for k, v := range more {
			m[k] = v
		}
		return m
	}
	set := func(m map[string]any) {
		mu.Lock()
		status = m
		mu.Unlock()
		st.status, st.asked, st.pairOpen, st.appQR = nil, false, false, ""
		st.poll.kick()
		sh.until(t, "the status", func() bool { return st.status != nil })
		sh.frames(20)
	}
	shots := func(name string) {
		for _, l := range []string{"en", "zh"} {
			i18n.SetLanguage(l)
			for _, dark := range []bool{false, true} {
				sh.tt.SetDark(dark)
				sh.frames(20)
				speechShot(sh, "remote-"+name+"-"+l+map[bool]string{false: "-light", true: "-dark"}[dark])
			}
		}
		i18n.SetLanguage("en")
		sh.tt.SetDark(false)
		sh.frames(4)
	}
	for _, id := range []string{"mobileRelay", "handoff"} {
		was, set := sAdvOpen[id]
		delete(sAdvOpen, id)
		t.Cleanup(func() {
			delete(sAdvOpen, id)
			if set {
				sAdvOpen[id] = was
			}
		})
	}

	set(base(map[string]any{"enabled": false, "hasToken": false, "accountEmail": nil, "state": "stopped", "pairingLink": nil}))
	has("off", "Use Alma from your phone", "Sign in with Google", "Self-hosted relay")
	hasNot("off", "End-to-end encryption", "Pair your phone", "Relay token")
	sh.clickSwitch(t, "Use Alma from your phone") // held until there is an account
	if sh.frames(4); st.busy || st.err != "" {
		t.Error("off, signed out: the switch asked the relay")
	}
	shots("off")
	sh.click(t, "Paste a token")
	sh.frames(4)
	if _, ok := sh.tt.Find("Get a token from your Alma account"); !ok {
		t.Errorf("off: no token field in %q", sh.tt.Texts())
	}
	shots("token")
	st.showManualToken = false

	set(base(nil))
	has("on", "Connected · relay.alma.now", "Pair your phone", "Install Alma on your phone", "someone@example.com", "End-to-end encryption")
	hasNot("on", "Sign in with Google", "Phones")
	shots("pair")

	seen := time.Now().Add(-40 * time.Minute).UnixMilli()
	set(base(map[string]any{"phones": map[string]any{"connectedNow": true, "lastSeenAt": time.Now().UnixMilli(), "devices": []any{
		map[string]any{"id": "p1", "name": "iPhone", "appVersion": "1.69 (202612021014)", "lastSeenAt": time.Now().UnixMilli(), "revocable": true},
		map[string]any{"id": "p2", "name": "Pixel 9", "appVersion": "10.17", "lastSeenAt": seen},
	}}}))
	has("phones", "Phones", "iPhone", "Pixel 9", "Connected now")
	hasNot("phones", "Install Alma on your phone")
	shots("phones")
	sh.click(t, "Pair a phone")
	sh.frames(4)
	has("pair another", "Install Alma on your phone", "Hide code")
	sh.click(t, "Hide code")
	sh.frames(4)
	hasNot("code hidden", "Install Alma on your phone")

	set(base(map[string]any{"state": "replaced"}))
	has("replaced", "Taken over", "Another computer took over")
	shots("replaced")

	set(base(map[string]any{"state": "error", "lastError": "Invalid relay token"}))
	has("refused", "Sign in again", "The relay needs a valid account token.")
	hasNot("refused", "Sign out")
	shots("refused")

	set(base(nil))
	sAdvOpen["mobileRelay"], sAdvOpen["handoff"] = true, true
	sh.frames(20)
	has("advanced", "Device name", "Relay server", "Pairing link", "Check connection", "Add a computer")
	hasNot("advanced", "Relay address", "alma://")
	sh.tt.Scroll(600, 700, 0, 100000)
	sh.frames(20)
	shots("advanced")
	sh.click(t, "Self-hosted")
	sh.frames(20)
	has("own relay", "Relay address", "Registration key", "Use this relay")
	sh.tt.Scroll(600, 700, 0, 100000)
	shots("own-relay")
}
