package app

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestMonkAuthStateLifecycle(t *testing.T) {
	raw := monkAuthBuildURL()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse built url: %v", err)
	}
	if u.Query().Get("client") != "tempoo" {
		t.Fatalf("expected client=tempoo, got %q", u.Query().Get("client"))
	}
	state := u.Query().Get("state")
	if len(state) < 16 {
		t.Fatalf("expected random state nonce, got %q", state)
	}
	if monkAuthConsumeState("wrong-state") {
		t.Fatal("wrong state must not validate")
	}
	if !monkAuthConsumeState(state) {
		t.Fatal("matching state should validate once")
	}
	if monkAuthConsumeState(state) {
		t.Fatal("state nonce must be single-use")
	}

	// Expired state must fail.
	monkAuthState.mu.Lock()
	monkAuthState.pending = "expired-nonce"
	monkAuthState.at = time.Now().Add(-monkAuthStateTTL - time.Minute)
	monkAuthState.mu.Unlock()
	if monkAuthConsumeState("expired-nonce") {
		t.Fatal("expired state must not validate")
	}
}

func TestMonkAuthAllowedBaseURL(t *testing.T) {
	if got := monkAuthAllowedBaseURL("https://monk.party/v1/"); got != "https://monk.party/v1" {
		t.Fatalf("monk.party should be allowed, got %q", got)
	}
	if got := monkAuthAllowedBaseURL("https://stage.monk.party/v1"); got != "https://stage.monk.party/v1" {
		t.Fatalf("stage.monk.party should be allowed, got %q", got)
	}
	for _, bad := range []string{"http://monk.party/v1", "https://evil.example/v1", "https://monk.party.evil.com/v1"} {
		if got := monkAuthAllowedBaseURL(bad); got != "" {
			t.Fatalf("base URL %q must be rejected, got %q", bad, got)
		}
	}
}

func TestMonkDeliverAuthLinkUnsolicitedPrefillsOnly(t *testing.T) {
	a := New()
	u, _ := url.Parse("tempoo://auth?key=sk-monk-test-1234567890abcdef")
	a.monkDeliverAuthLink(u)
	if a.cv.qs.key != "sk-monk-test-1234567890abcdef" || a.cv.qs.pick != "monk" {
		t.Fatalf("unsolicited valid key should prefill qs safely, got key=%q pick=%q", a.cv.qs.key, a.cv.qs.pick)
	}
	if a.cv.qs.busy != "" {
		t.Fatalf("unsolicited link must not auto-connect without state, busy=%q", a.cv.qs.busy)
	}

	// Non-monk key is rejected.
	a2 := New()
	uBad, _ := url.Parse("tempoo://auth?key=sk-proj-notmonk12345678")
	a2.monkDeliverAuthLink(uBad)
	if a2.cv.qs.key != "" {
		t.Fatalf("non-monk key must be rejected, got %q", a2.cv.qs.key)
	}
}

func TestMenusDeepLinkAcceptsTempooScheme(t *testing.T) {
	got := menusDeepLink([]string{"--flag", "tempoo://auth?key=sk-monk-123"})
	if !strings.HasPrefix(got, "tempoo://auth") {
		t.Fatalf("expected tempoo:// deep link, got %q", got)
	}
	id, slot, ok := sessionLinkParse("tempoo://thread/abc/message/m1")
	if !ok || id != "abc" || slot != "m1" {
		t.Fatalf("sessionLinkParse should accept tempoo://, got (%q, %q, %v)", id, slot, ok)
	}
}
