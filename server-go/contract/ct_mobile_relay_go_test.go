//go:build contract

package contract

import (
	"testing"
	"time"
)

// What the Remote Access config writes leave in the settings row, which the
// Go server owns (internal/mobilerelay): the stored mobileRelay section,
// the settings_updated broadcast and the retired codes.

func TestCtMobileRelayStored(t *testing.T) {
	c := newClient(t)
	st := c.get("/api/mobile-relay/status").Want(200).Obj()
	if st["hasToken"] == true || st["enabled"] == true {
		t.Skipf("this server already has Remote Access set up (enabled=%v hasToken=%v); the test would replace it", st["enabled"], st["hasToken"])
	}
	beforeRelay, _ := c.get("/api/settings").Want(200).Obj()["mobileRelay"].(map[string]any)
	t.Cleanup(func() {
		c.post("/api/mobile-relay/disable", nil)
		c.post("/api/mobile-relay/token", map[string]any{"relayToken": ""})
		restore := map[string]any{"enabled": false, "serverUrl": "", "connectCode": ""}
		for k, v := range beforeRelay {
			if k != "registrationKey" && k != "retiredCodes" {
				restore[k] = v
			}
		}
		c.put("/api/settings", map[string]any{"mobileRelay": restore})
	})
	stored := func() map[string]any {
		t.Helper()
		m, _ := c.get("/api/settings").Want(200).Obj()["mobileRelay"].(map[string]any)
		if m == nil {
			t.Fatalf("no mobileRelay section")
		}
		return m
	}

	// route: POST /api/mobile-relay/enable
	// No body at all reads as an empty one.
	wantErr(t, c.post("/api/mobile-relay/enable", nil), 400, "Relay server URL must start with http:// or https://")

	ws := wsDial(t, "/ws/settings")
	mark := ws.mark()
	token := ctFakeRelayToken("go-ct@example.invalid")
	e := c.post("/api/mobile-relay/enable", map[string]any{"serverUrl": ctRelayURL + "/", "e2eEncryption": false, "relayToken": " " + token}).Want(200).Obj()
	assertShape(t, "enable", e, mobileRelayStatusShape)
	if e["hasToken"] != true || e["accountEmail"] != "go-ct@example.invalid" || e["state"] == "connected" {
		t.Fatalf("enable with a token: %v", e)
	}
	ev := ws.waitFor(mark, 5*time.Second, "settings_updated with the relay", func(m map[string]any) bool {
		return m["type"] == "settings_updated" && dig(m, "data", "mobileRelay", "serverUrl") == ctRelayURL
	})
	if _, ok := ev["timestamp"].(string); !ok {
		t.Fatalf("settings_updated: %v", ev)
	}
	// route: GET /api/mobile-relay/sign-in
	// How the sign-in stands, alone and in the status alike: a key for a
	// relay of one's own never runs out here.
	signIn := obj{"state": "string", "expiresAt": "number|null", "reason": "string|null", "needsSignIn": "bool"}
	assertShape(t, "signIn", e["signIn"], signIn)
	if si := c.get("/api/mobile-relay/sign-in").Want(200).Obj(); si["needsSignIn"] != false {
		t.Fatalf("sign-in: %v", si)
	} else {
		assertShape(t, "sign-in", si, signIn)
	}

	s := stored()
	code := str(s["connectCode"])
	if s["enabled"] != true || s["serverUrl"] != ctRelayURL || len(code) != 43 || s["e2eEncryption"] != false || s["registrationKey"] != token {
		t.Fatalf("stored after enable: %v", s)
	}
	if dig(ev, "data", "mobileRelay", "connectCode") != code {
		t.Fatalf("broadcast and row differ: %v", ev)
	}

	// route: POST /api/mobile-relay/regenerate
	// The replaced code is kept, newest last, so its phones hear "pair again".
	c.post("/api/mobile-relay/regenerate", nil).Want(200)
	s = stored()
	retired, _ := s["retiredCodes"].([]any)
	if str(s["connectCode"]) == code || len(retired) == 0 || dig(retired[len(retired)-1], "code") != code {
		t.Fatalf("stored after regenerate: %v", s)
	}
	if _, ok := dig(retired[len(retired)-1], "at").(float64); !ok {
		t.Fatalf("retired entry: %v", retired)
	}
	for i := 0; i < 3; i++ {
		c.post("/api/mobile-relay/regenerate", nil).Want(200)
	}
	if retired, _ = stored()["retiredCodes"].([]any); len(retired) != 3 {
		t.Fatalf("retired codes are capped at 3: %v", retired)
	}

	// route: POST /api/mobile-relay/token
	// An empty token removes the key rather than storing "".
	tk := c.post("/api/mobile-relay/token", map[string]any{"relayToken": "   "}).Want(200).Obj()
	if tk["hasToken"] != false {
		t.Fatalf("clear token: %v", tk)
	}
	if _, ok := stored()["registrationKey"]; ok {
		t.Fatalf("registrationKey kept: %v", stored())
	}

	// route: POST /api/mobile-relay/disable
	d := c.post("/api/mobile-relay/disable", nil).Want(200).Obj()
	if d["enabled"] != false || d["state"] != "stopped" || stored()["enabled"] != false {
		t.Fatalf("disable: %v", d)
	}

	// route: GET /api/mobile-relay/status
	// A non-boolean e2eEncryption in the row reads as on.
	cur := stored()
	cur["e2eEncryption"] = "no"
	c.put("/api/settings", map[string]any{"mobileRelay": cur}).Want(200)
	if g := c.get("/api/mobile-relay/status").Want(200).Obj(); g["e2eEncryption"] != true || g["enabled"] != false {
		t.Fatalf("status with a string e2eEncryption: %v", g)
	}
}
