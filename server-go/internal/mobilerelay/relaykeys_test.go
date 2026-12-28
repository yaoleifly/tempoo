package mobilerelay

import (
	"encoding/base64"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func relayObj(t *testing.T, raw string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	o, _ := jsonx.AsObject(v)
	return o
}

func fakeAccountToken(email string) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"none"}`)) + "." + enc([]byte(`{"email":"`+email+`"}`)) + ".sig"
}

// The same cases as electron/mobile-relay-keys.test.ts.
func TestKeysForMove(t *testing.T) {
	jwt := fakeAccountToken("me@x.test")
	str := func(s string) *string { return &s }
	for _, c := range []struct {
		name, relay, to string
		given           *string
		key, away       string
	}{
		{"same relay keeps its key", `{"serverUrl":"https://a.test","registrationKey":"ka"}`, "https://a.test", nil, "ka", ""},
		{"the account's token stays with the official relay", `{"serverUrl":"https://relay.alma.now","registrationKey":"` + jwt + `"}`, "https://a.test", nil,
			"", `{"https://relay.alma.now":"` + jwt + `"}`},
		{"a key given with the move wins", `{"serverUrl":"https://relay.alma.now","registrationKey":"` + jwt + `"}`, "https://a.test", str("ka"),
			"ka", `{"https://relay.alma.now":"` + jwt + `"}`},
		{"back to the official relay", `{"serverUrl":"https://a.test","registrationKey":"ka","registrationKeys":{"https://relay.alma.now":"` + jwt + `"}}`, "https://relay.alma.now", nil,
			jwt, `{"https://a.test":"ka"}`},
		{"a self-hosted key never goes to the official relay", `{"serverUrl":"https://a.test","registrationKey":"ka"}`, "https://relay.alma.now", nil,
			"", `{"https://a.test":"ka"}`},
		{"the account's token, stored with a self-hosted relay before keys were kept apart", `{"serverUrl":"https://a.test","registrationKey":"` + jwt + `"}`, "https://relay.alma.now", nil,
			jwt, ""},
		{"no address yet is the official relay", `{"registrationKey":"` + jwt + `"}`, "https://relay.alma.now", nil, jwt, ""},
		{"nor is the old address another relay", `{"serverUrl":"https://alma-relay.yetoneful.workers.dev","registrationKey":"` + jwt + `"}`, "https://relay.alma.now", nil, jwt, ""},
		{"clearing the key", `{"serverUrl":"https://a.test","registrationKey":"ka"}`, "https://a.test", str(""), "", ""},
		{"junk put away is dropped", `{"serverUrl":"https://a.test","registrationKeys":{"https://b.test":7,"https://c.test":"","https://d.test":"kd"}}`, "https://a.test", nil,
			"", `{"https://d.test":"kd"}`},
		{"from one self-hosted relay to another", `{"serverUrl":"https://a.test","registrationKey":"ka","registrationKeys":{"https://b.test":"kb"}}`, "https://b.test", nil,
			"kb", `{"https://a.test":"ka"}`},
	} {
		st := relayObj(t, `{"mobileRelay":`+c.relay+`}`)
		cfg, ok := readConfig(st)
		if !ok {
			t.Fatalf("%s: config refused", c.name)
		}
		key, away := keysForMove(cfg, st, c.to, c.given)
		got := ""
		if away != nil {
			got = string(jsonx.Marshal(away))
		}
		if key != c.key || got != c.away {
			t.Errorf("%s: key %q, away %s; want %q, %s", c.name, key, got, c.key, c.away)
		}
	}
}

func TestEnableKeepsKeysApart(t *testing.T) {
	jwt := fakeAccountToken("me@x.test")
	reg, f := setup(t, `{"mobileRelay":{"enabled":true,"serverUrl":"https://relay.alma.now","connectCode":"c0","e2eEncryption":false,"registrationKey":"`+jwt+`"}}`)
	move := func(body, tail string) {
		t.Helper()
		if w, err := routetest.Do(t, reg, "POST", "/api/mobile-relay/enable", body); err != nil || w.Code != 200 {
			t.Fatalf("enable %s: %v %v", body, w, err)
		}
		if got, want := stored(t, f), `{"mobileRelay":{"enabled":true,"serverUrl":`+tail+`}}`; got != want {
			t.Fatalf("after %s\nstored %s\nwant   %s", body, got, want)
		}
	}
	move(`{"serverUrl":"https://r.test","relayToken":"ka"}`,
		`"https://r.test","connectCode":"c0","e2eEncryption":false,"registrationKey":"ka","registrationKeys":{"https://relay.alma.now":"`+jwt+`"}`)
	move(`{"serverUrl":"https://relay.alma.now"}`,
		`"https://relay.alma.now","connectCode":"c0","e2eEncryption":false,"registrationKey":"`+jwt+`","registrationKeys":{"https://r.test":"ka"}`)
	move(`{"serverUrl":"https://r.test"}`,
		`"https://r.test","connectCode":"c0","e2eEncryption":false,"registrationKey":"ka","registrationKeys":{"https://relay.alma.now":"`+jwt+`"}`)
}

func TestTeamRelayReady(t *testing.T) {
	for _, c := range []struct {
		url, key string
		want     bool
	}{
		{"", "", false},
		{"https://relay.alma.now", "", false},
		{"https://relay.alma.now", "k", true},
		{"https://r.test", "", true}, // it may be open: it answers for itself
	} {
		if got := TeamRelayReady(c.url, c.key); got != c.want {
			t.Errorf("TeamRelayReady(%q, %q) = %v", c.url, c.key, got)
		}
	}
}
